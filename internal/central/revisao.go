package central

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/refs"
)

// ResultadosRevisao são os vereditos aceitos para uma rodada de revisão.
var ResultadosRevisao = []string{"aprovada", "devolvida", "bloqueada", "falhou"}

// CausasRetorno são as causas controladas de retorno de uma rodada de revisão.
var CausasRetorno = []string{"codigo", "ci", "rebase", "evidencia_insuficiente", "escopo", "spec", "outro"}

// LimiteObservacao é o tamanho máximo, em runas, da observação de revisão ou telemetria.
const LimiteObservacao = 500

// AchadosRevisao guarda os totais por severidade de uma rodada de revisão. Um ponteiro nil
// significa informação ausente; um ponteiro não-nil com 0/0/0 significa zero achados confirmados.
type AchadosRevisao struct {
	Bloqueante int `json:"bloqueante"`
	Serio      int `json:"serio"`
	Menor      int `json:"menor"`
}

// Total é a soma dos achados da rodada.
func (a AchadosRevisao) Total() int { return a.Bloqueante + a.Serio + a.Menor }

// ParseAchados interpreta "bloqueante=2,serio=1,menor=3" ou "0"/"zero"/"nenhum" para zero achados.
func ParseAchados(s string) (*AchadosRevisao, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil, uso("--achados vazio", "use bloqueante=N,serio=N,menor=N ou 0")
	}
	low := strings.ToLower(t)
	if low == "0" || low == "zero" || low == "nenhum" {
		return &AchadosRevisao{}, nil
	}
	var out AchadosRevisao
	vistos := map[string]bool{}
	for _, parte := range strings.Split(t, ",") {
		parte = strings.TrimSpace(parte)
		if parte == "" {
			return nil, uso(fmt.Sprintf("--achados %q inválido", s), "use bloqueante=N,serio=N,menor=N ou 0")
		}
		k, v, ok := strings.Cut(parte, "=")
		if !ok {
			return nil, uso(fmt.Sprintf("--achados %q inválido: falta '=' em %q", s, parte), "use bloqueante=N,serio=N,menor=N ou 0")
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "sério" {
			k = "serio"
		}
		if vistos[k] {
			return nil, uso(fmt.Sprintf("--achados: severidade %q repetida", k), "")
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			return nil, uso(fmt.Sprintf("--achados: valor %q inválido para %s", v, k), "use inteiro >= 0")
		}
		switch k {
		case "bloqueante":
			out.Bloqueante = n
		case "serio":
			out.Serio = n
		case "menor":
			out.Menor = n
		default:
			return nil, uso(fmt.Sprintf("--achados: severidade %q desconhecida", k), "use bloqueante, serio e menor")
		}
		vistos[k] = true
	}
	return &out, nil
}

// RevisaoRodada é o registro estruturado de uma rodada de revisão de uma US (US #87 / 2B).
type RevisaoRodada struct {
	ID           int64           `json:"id"`
	Projeto      string          `json:"projeto"`
	Ref          int             `json:"ref"`
	US           string          `json:"us"`
	OndaID       int64           `json:"onda_id"`
	Ciclo        int             `json:"ciclo"`
	Rodada       int             `json:"rodada"`
	ReservaID    *int64          `json:"reserva_id,omitempty"`
	Geracao      *int64          `json:"geracao,omitempty"`
	SHA          *string         `json:"sha"`
	Resultado    string          `json:"resultado"`
	Modelo       *string         `json:"modelo"`
	Esforco      *string         `json:"esforco"`
	Familia      *string         `json:"familia"`
	Achados      *AchadosRevisao `json:"achados"`
	CausaRetorno *string         `json:"causa_retorno"`
	Observacao   *string         `json:"observacao"`
	RegistradaEm string          `json:"registrada_em"`
	AtualizadaEm string          `json:"atualizada_em"`
}

// NovaRevisao são os dados para registrar (ou corrigir) uma rodada de revisão.
type NovaRevisao struct {
	Ciclo             *int            `json:"ciclo,omitempty"`
	Rodada            int             `json:"rodada"`
	ReservaID         *int64          `json:"reserva_id,omitempty"`
	Geracao           *int64          `json:"geracao,omitempty"`
	Pane              *string         `json:"pane,omitempty"`
	SHA               *string         `json:"sha,omitempty"`
	Resultado         string          `json:"resultado"`
	Modelo            *string         `json:"modelo,omitempty"`
	Esforco           *string         `json:"esforco,omitempty"`
	Familia           *string         `json:"familia,omitempty"`
	Achados           *AchadosRevisao `json:"achados,omitempty"`
	CausaRetorno      *string         `json:"causa_retorno,omitempty"`
	Observacao        *string         `json:"observacao,omitempty"`
	CorrigirHistorico bool            `json:"corrigir_historico,omitempty"`
}

// ResultadoRegistroRevisao é o retorno de RegistrarRevisao.
type ResultadoRegistroRevisao struct {
	Revisao    RevisaoRodada `json:"revisao"`
	Criada     bool          `json:"criada"`
	Atualizada bool          `json:"atualizada"`
}

func normalizarSHAOpt(v *string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s := strings.ToLower(strings.TrimSpace(*v))
	if len(s) < 7 || len(s) > 40 {
		return nil, uso(fmt.Sprintf("--sha %q inválido", *v), "use um hash hexadecimal git (7 a 40 caracteres)")
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return nil, uso(fmt.Sprintf("--sha %q inválido", *v), "use apenas dígitos hexadecimais (0-9, a-f)")
		}
	}
	return &s, nil
}

func normalizarTextoCurto(nome string, v *string, limite int) (*string, error) {
	if v == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*v)
	if s == "" {
		return nil, uso(nome+" vazio", "")
	}
	if temControle(s) {
		return nil, uso(nome+" com caractere de controle", "use texto simples numa linha")
	}
	if utf8.RuneCountInString(s) > limite {
		return nil, uso(fmt.Sprintf("%s com mais de %d caracteres", nome, limite), "")
	}
	return &s, nil
}

func validarAchados(a *AchadosRevisao) error {
	if a == nil {
		return nil
	}
	if a.Bloqueante < 0 || a.Serio < 0 || a.Menor < 0 {
		return uso("contagem de achados negativa", "use inteiros >= 0")
	}
	return nil
}

func validarNovaRevisao(n *NovaRevisao) error {
	if n.Rodada < 1 {
		return uso("--rodada precisa ser 1 ou mais", "")
	}
	if n.Ciclo != nil && *n.Ciclo < 1 {
		return uso("--ciclo precisa ser 1 ou mais", "")
	}
	if !contem(ResultadosRevisao, n.Resultado) {
		return uso(fmt.Sprintf("resultado %q inválido", n.Resultado), "use "+strings.Join(ResultadosRevisao, ", "))
	}
	var err error
	if n.SHA, err = normalizarSHAOpt(n.SHA); err != nil {
		return err
	}
	if err = validarModelo("--modelo", n.Modelo); err != nil {
		return err
	}
	if err = validarModelo("--esforco", n.Esforco); err != nil {
		return err
	}
	if n.Familia != nil {
		if err = validarModelo("--familia", n.Familia); err != nil {
			return err
		}
		f := strings.ToLower(*n.Familia)
		n.Familia = &f
	}
	if err = validarAchados(n.Achados); err != nil {
		return err
	}
	if n.CausaRetorno != nil {
		c := strings.ToLower(strings.TrimSpace(*n.CausaRetorno))
		if !contem(CausasRetorno, c) {
			return uso(fmt.Sprintf("--causa-retorno %q inválida", *n.CausaRetorno), "use "+strings.Join(CausasRetorno, ", "))
		}
		if n.Resultado == "aprovada" {
			return uso("--causa-retorno não se aplica a revisão aprovada", "remova --causa-retorno ou use resultado devolvida/bloqueada/falhou")
		}
		n.CausaRetorno = &c
	}
	if n.Observacao, err = normalizarTextoCurto("--observacao", n.Observacao, LimiteObservacao); err != nil {
		return err
	}
	if n.ReservaID != nil && *n.ReservaID <= 0 {
		return uso("--reserva precisa ser 1 ou mais", "")
	}
	if n.Geracao != nil && *n.Geracao <= 0 {
		return uso("--geracao precisa ser 1 ou mais", "")
	}
	if n.Pane != nil {
		p := strings.TrimSpace(*n.Pane)
		if p == "" || len(p) > 128 || !utf8.ValidString(p) || temControle(p) {
			return uso("--pane inválido (1 a 128 bytes, sem caractere de controle)", "")
		}
		n.Pane = &p
	}
	return nil
}

func achadosIguais(a, b *AchadosRevisao) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func revisarIgual(a RevisaoRodada, sha, modelo, esforco, familia, causa, obs *string, resultado string, achados *AchadosRevisao) bool {
	return a.Resultado == resultado &&
		iguais(a.SHA, sha) &&
		iguais(a.Modelo, modelo) &&
		iguais(a.Esforco, esforco) &&
		iguais(a.Familia, familia) &&
		achadosIguais(a.Achados, achados) &&
		iguais(a.CausaRetorno, causa) &&
		iguais(a.Observacao, obs)
}

func detalheRevisao(r RevisaoRodada) map[string]any {
	d := map[string]any{
		"ciclo":     r.Ciclo,
		"rodada":    r.Rodada,
		"resultado": r.Resultado,
	}
	if r.SHA != nil {
		d["sha"] = *r.SHA
	}
	if r.Modelo != nil {
		d["modelo"] = *r.Modelo
	}
	if r.Esforco != nil {
		d["esforco"] = *r.Esforco
	}
	if r.Familia != nil {
		d["familia"] = *r.Familia
	}
	if r.Achados != nil {
		d["achados"] = map[string]any{
			"bloqueante": r.Achados.Bloqueante,
			"serio":      r.Achados.Serio,
			"menor":      r.Achados.Menor,
		}
	} else {
		d["achados"] = nil
	}
	if r.CausaRetorno != nil {
		d["causa_retorno"] = *r.CausaRetorno
	}
	if r.Observacao != nil {
		d["observacao"] = *r.Observacao
	}
	return d
}

// RegistrarRevisao registra ou corrige uma rodada de revisão da US. É idempotente para reenvios
// idênticos da mesma (US, ciclo, rodada); quando algum campo muda, atualiza o registro sem dupla
// contagem e grava o estado anterior no diário.
func (s *Store) RegistrarRevisao(ctx context.Context, coord *Coordenador, ref refs.US, n NovaRevisao) (ResultadoRegistroRevisao, error) {
	if err := validarNovaRevisao(&n); err != nil {
		return ResultadoRegistroRevisao{}, err
	}
	var res ResultadoRegistroRevisao
	err := s.escrever(ctx, func(tx *tx) error {
		alvo, err := operarUS(ctx, tx, ref, coord)
		if err != nil {
			return err
		}
		var cicloAtual int
		var modRev, esfRev *string
		if err := tx.QueryRowContext(ctx, `SELECT ciclo, modelo_revisor, esforco_revisor FROM us WHERE projeto = ? AND ref = ?`, alvo.Projeto, alvo.Ref).
			Scan(&cicloAtual, &modRev, &esfRev); err != nil {
			return err
		}
		res, err = s.registrarRevisaoTx(ctx, tx, coord, alvo, cicloAtual, modRev, esfRev, n)
		if err == nil && res.Criada {
			return s.fimRevisaoTx(ctx, tx, alvo, res.Revisao)
		}
		return err
	})
	return res, err
}

// proximoCiclo devolve o próximo número de ciclo quando a US reabre ou reinicia noutra onda.
func proximoCiclo(atual int, avancar bool) int {
	if atual < 1 {
		atual = 1
	}
	if avancar {
		return atual + 1
	}
	return atual
}

func (s *Store) registrarRevisaoTx(ctx context.Context, tx *tx, coord *Coordenador, alvo usAlvo, cicloAtual int, modRev, esfRev *string, n NovaRevisao) (ResultadoRegistroRevisao, error) {
	ciclo := cicloAtual
	if n.Ciclo != nil {
		ciclo = *n.Ciclo
	}
	existente, achou, err := s.lerRevisaoRodada(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, n.Rodada)
	if err != nil {
		return ResultadoRegistroRevisao{}, err
	}
	var modelo, esforco, familia *string
	if achou {
		// Ao reenviar uma rodada já gravada, campos de identidade omitidos preservam os da decisão
		// existente (se for do mesmo produtor) em vez de herdar o modelo atual da US.
		modelo, esforco, familia = herdarIdentidadeDaDecisao(existente, true, n.ReservaID, n.Geracao, n.Modelo, n.Esforco, n.Familia)
		if familia == nil && modelo != nil {
			if f, ok := FamiliaDe(*modelo); ok {
				ch := f.Chave
				familia = &ch
			}
		}
	} else {
		// Na criação: quando a US está sob controle 2E ou a entrega traz reserva/geração explícitos,
		// NÃO herda modelo/esforço antigos da US (podem ser de uma rodada anterior, B1 R11); a
		// identidade omitida será preenchida a partir do controle conferido da tentativa atual em
		// verificarEntregaRevisao. Em US legada sem controle, preserva a herança da US.
		modelo, esforco, familia = n.Modelo, n.Esforco, n.Familia
		controlada := n.ReservaID != nil || n.Geracao != nil
		if !controlada && s.ultima >= 24 {
			_ = tx.QueryRowContext(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM despacho_controle
					WHERE projeto = ? AND ref = ? AND papel = 'revisao'
				)`, alvo.Projeto, alvo.Ref).Scan(&controlada)
		}
		if !controlada {
			if modelo == nil && modRev != nil {
				modelo = modRev
				if esforco == nil {
					esforco = esfRev
				}
			}
		}
		if familia == nil && modelo != nil {
			if f, ok := FamiliaDe(*modelo); ok {
				ch := f.Chave
				familia = &ch
			}
		}
	}
	// Preserva idempotência para repetição integralmente idêntica de decisão já gravada,
	// incluindo repetição histórica identificada da mesma tentativa produtora (reserva/geração).
	// Entregas carregando reserva/geração de OUTRA tentativa (ex.: geração antiga em corrida na
	// mesma rodada) não casam aqui e caem na rejeição de tentativa encerrada.
	if achou && revisarIgual(existente, n.SHA, modelo, esforco, familia, n.CausaRetorno, n.Observacao, n.Resultado, n.Achados) {
		mesmaTentativa := true
		if n.ReservaID != nil && (existente.ReservaID == nil || *existente.ReservaID != *n.ReservaID) {
			mesmaTentativa = false
		}
		if n.Geracao != nil && (existente.Geracao == nil || *existente.Geracao != *n.Geracao) {
			mesmaTentativa = false
		}
		if n.ReservaID == nil && n.Geracao == nil && n.Pane != nil && strings.TrimSpace(*n.Pane) != "" {
			mesmaTentativa = false
		}
		if mesmaTentativa && n.Pane != nil && strings.TrimSpace(*n.Pane) != "" && existente.ReservaID != nil && s.ultima >= 24 {
			var paneProd sql.NullString
			errPn := tx.QueryRowContext(ctx, `
				SELECT COALESCE(NULLIF(dc.pane_observado, ''), r.pane_id)
				FROM reserva r
				LEFT JOIN despacho_controle dc ON dc.reserva_id = r.id
				WHERE r.id = ?`, *existente.ReservaID).Scan(&paneProd)
			if errPn == nil && paneProd.Valid && strings.TrimSpace(paneProd.String) != "" &&
				strings.TrimSpace(*n.Pane) != strings.TrimSpace(paneProd.String) {
				mesmaTentativa = false
			}
		}
		if mesmaTentativa {
			return ResultadoRegistroRevisao{Revisao: existente, Criada: false, Atualizada: false}, nil
		}
	}
	// Antes de prosseguir, recusa entrega carregando reserva/geração/pane de outra tentativa
	// quando há reserva ativa de revisão diferente (ex.: corrida concorrente entre gerações).
	if !n.CorrigirHistorico {
		if err := s.verificarTentativaAtivaNaoDivergente(ctx, tx, alvo.Projeto, alvo.Ref, n.ReservaID, n.Geracao, n.Pane); err != nil {
			return ResultadoRegistroRevisao{}, err
		}
	}
	if n.CorrigirHistorico {
		// Correção histórica explícita só pode alterar um registro histórico já existente e encerrado,
		// preservando o produtor original (reserva_id/geracao).
		if err := s.verificarCorrecaoHistoricaRevisao(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, n.Rodada, achou, existente, n.ReservaID, n.Geracao); err != nil {
			return ResultadoRegistroRevisao{}, err
		}
	} else {
		// Qualquer alteração em rodada encerrada (resultado, SHA, achados, causa, observação ou identidade)
		// exige --corrigir-historico explícito. O encerramento é determinado pelo vínculo do registro.
		if achou {
			if err := s.verificarTentativaEncerradaRevisao(ctx, tx, existente); err != nil {
				return ResultadoRegistroRevisao{}, err
			}
		}
		// Valida vínculo da tentativa produtora (reserva, geração, pane), SHA obrigatório e identidade
		// efetiva pós-herança (modelo, família e esforço separadamente) antes de aceitar a entrega.
		modelo, esforco, familia, err = s.verificarEntregaRevisao(ctx, tx, alvo.Projeto, alvo.Ref, alvo.ondaID, cicloAtual, ciclo, n.Rodada, n.Resultado, n.ReservaID, n.Geracao, n.Pane, n.SHA, modelo, esforco, familia)
		if err != nil {
			return ResultadoRegistroRevisao{}, err
		}
	}
	if achou {
		agora := s.agora()
		var informados bool
		var b, se, me any
		if n.Achados != nil {
			informados = true
			b, se, me = n.Achados.Bloqueante, n.Achados.Serio, n.Achados.Menor
		}
		if s.ultima >= 24 {
			if _, err := tx.ExecContext(ctx, `SELECT set_config('orq.escritor_revisao_2e', 'on', true)`); err != nil {
				return ResultadoRegistroRevisao{}, err
			}
		}
		if s.ultima >= 24 && !n.CorrigirHistorico {
			if _, err := tx.ExecContext(ctx, `UPDATE revisao_rodada
				SET sha = ?, resultado = ?, modelo = ?, esforco = ?, familia = ?,
				    achados_informados = ?, achados_bloqueante = ?, achados_serio = ?, achados_menor = ?,
				    causa_retorno = ?, observacao = ?, atualizada_em = ?,
				    reserva_id = COALESCE(?, reserva_id), geracao = COALESCE(?, geracao)
				WHERE id = ?`,
				n.SHA, n.Resultado, modelo, esforco, familia,
				informados, b, se, me,
				n.CausaRetorno, n.Observacao, agora,
				n.ReservaID, n.Geracao, existente.ID); err != nil {
				return ResultadoRegistroRevisao{}, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE revisao_rodada
				SET sha = ?, resultado = ?, modelo = ?, esforco = ?, familia = ?,
				    achados_informados = ?, achados_bloqueante = ?, achados_serio = ?, achados_menor = ?,
				    causa_retorno = ?, observacao = ?, atualizada_em = ?
				WHERE id = ?`,
				n.SHA, n.Resultado, modelo, esforco, familia,
				informados, b, se, me,
				n.CausaRetorno, n.Observacao, agora, existente.ID); err != nil {
				return ResultadoRegistroRevisao{}, err
			}
		}
		novo, _, err := s.lerRevisaoRodada(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, n.Rodada)
		if err != nil {
			return ResultadoRegistroRevisao{}, err
		}
		if !n.CorrigirHistorico && ciclo == cicloAtual && novo.ReservaID != nil {
			// A US mostra o par completo do produtor da decisão, inclusive nulo quando desconhecido,
			// para nunca misturar com campos de rodada anterior (S1 R13, R15).
			if !iguais(modRev, novo.Modelo) || !iguais(esfRev, novo.Esforco) {
				if _, err := tx.ExecContext(ctx, `UPDATE us SET modelo_revisor = ?, esforco_revisor = ?, atualizado_em = ? WHERE projeto = ? AND ref = ?`,
					novo.Modelo, novo.Esforco, agora, alvo.Projeto, alvo.Ref); err != nil {
					return ResultadoRegistroRevisao{}, err
				}
			}
		}
		det := detalheRevisao(novo)
		det["atualizada"] = true
		det["anterior"] = detalheRevisao(existente)
		if err := s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.revisao", detalhe: det}); err != nil {
			return ResultadoRegistroRevisao{}, err
		}
		return ResultadoRegistroRevisao{Revisao: novo, Criada: false, Atualizada: true}, nil
	}
	agora := s.agora()
	var informados bool
	var b, se, me any
	if n.Achados != nil {
		informados = true
		b, se, me = n.Achados.Bloqueante, n.Achados.Serio, n.Achados.Menor
	}
	if s.ultima >= 24 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO revisao_rodada
			(projeto, ref, onda_id, ciclo, rodada, reserva_id, geracao, sha, resultado, modelo, esforco, familia,
			 achados_informados, achados_bloqueante, achados_serio, achados_menor,
			 causa_retorno, observacao, registrada_em, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, n.Rodada, n.ReservaID, n.Geracao, n.SHA, n.Resultado, modelo, esforco, familia,
			informados, b, se, me,
			n.CausaRetorno, n.Observacao, agora, agora); err != nil {
			return ResultadoRegistroRevisao{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `INSERT INTO revisao_rodada
			(projeto, ref, onda_id, ciclo, rodada, sha, resultado, modelo, esforco, familia,
			 achados_informados, achados_bloqueante, achados_serio, achados_menor,
			 causa_retorno, observacao, registrada_em, atualizada_em)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			alvo.Projeto, alvo.Ref, alvo.ondaID, ciclo, n.Rodada, n.SHA, n.Resultado, modelo, esforco, familia,
			informados, b, se, me,
			n.CausaRetorno, n.Observacao, agora, agora); err != nil {
			return ResultadoRegistroRevisao{}, err
		}
	}
	novo, _, err := s.lerRevisaoRodada(ctx, tx, alvo.Projeto, alvo.Ref, ciclo, n.Rodada)
	if err != nil {
		return ResultadoRegistroRevisao{}, err
	}
	if !n.CorrigirHistorico && ciclo == cicloAtual && novo.ReservaID != nil {
		// A US mostra o par completo do produtor da decisão, inclusive nulo quando desconhecido,
		// para nunca misturar com campos de rodada anterior (S1 R13, R15).
		if !iguais(modRev, novo.Modelo) || !iguais(esfRev, novo.Esforco) {
			if _, err := tx.ExecContext(ctx, `UPDATE us SET modelo_revisor = ?, esforco_revisor = ?, atualizado_em = ? WHERE projeto = ? AND ref = ?`,
				novo.Modelo, novo.Esforco, agora, alvo.Projeto, alvo.Ref); err != nil {
				return ResultadoRegistroRevisao{}, err
			}
		}
	}
	if err := s.registrar(ctx, tx, evento{coordenador: autor(coord, alvo), ondaID: alvo.ondaID, projeto: alvo.Projeto, ref: alvo.Ref, tipo: "us.revisao", detalhe: detalheRevisao(novo)}); err != nil {
		return ResultadoRegistroRevisao{}, err
	}
	return ResultadoRegistroRevisao{Revisao: novo, Criada: true, Atualizada: false}, nil
}

// mesmoProdutorDaDecisao diz se a entrega identificada por (reservaID, geracao) vem do mesmo produtor
// da decisão já gravada na rodada. Entrega sem identificação é a repetição legada da própria decisão
// (precedente da 2C); entrega identificada só é do mesmo produtor se cada ID informado coincide com
// o vínculo gravado na decisão.
func mesmoProdutorDaDecisao(existente RevisaoRodada, reservaID, geracao *int64) bool {
	if reservaID == nil && geracao == nil {
		return true
	}
	if reservaID != nil && (existente.ReservaID == nil || *existente.ReservaID != *reservaID) {
		return false
	}
	if geracao != nil && (existente.Geracao == nil || *existente.Geracao != *geracao) {
		return false
	}
	return true
}

// herdarIdentidadeDaDecisao é a única regra que completa modelo, esforço e família omitidos numa
// entrega a partir da decisão já gravada na mesma (US, ciclo, rodada). Serve à revisão direta e à
// projeção da entrega combinada na US e no diário, para que as duas saídas não divirjam.
//
//   - Sem decisão ou de outro produtor: nada é herdado (a troca de produtor nunca carrega o par
//     anterior; os campos desconhecidos ficam nulos ou vêm da evidência da tentativa atual).
//   - Mesmo produtor com modelo omitido: herda o modelo e, se omitidos, esforço e família.
//   - Mesmo produtor com o mesmo modelo: herda o esforço omitido (repetição da mesma decisão).
//   - Mesmo produtor com outro modelo: é correção explícita; não herda o esforço do modelo antigo.
func herdarIdentidadeDaDecisao(existente RevisaoRodada, achou bool, reservaID, geracao *int64, modelo, esforco, familia *string) (*string, *string, *string) {
	if !achou || !mesmoProdutorDaDecisao(existente, reservaID, geracao) {
		return modelo, esforco, familia
	}
	if modelo == nil {
		modelo = existente.Modelo
		if esforco == nil {
			esforco = existente.Esforco
		}
		if familia == nil {
			familia = existente.Familia
		}
		return modelo, esforco, familia
	}
	if esforco == nil && existente.Modelo != nil && strings.EqualFold(strings.TrimSpace(*modelo), strings.TrimSpace(*existente.Modelo)) {
		esforco = existente.Esforco
	}
	return modelo, esforco, familia
}

func scanRevisao(scan func(dest ...any) error) (RevisaoRodada, error) {
	var r RevisaoRodada
	var inf bool
	var b, se, me *int
	if err := scan(&r.ID, &r.Projeto, &r.Ref, &r.OndaID, &r.Ciclo, &r.Rodada, &r.ReservaID, &r.Geracao, &r.SHA, &r.Resultado, &r.Modelo, &r.Esforco, &r.Familia, &inf, &b, &se, &me, &r.CausaRetorno, &r.Observacao, &r.RegistradaEm, &r.AtualizadaEm); err != nil {
		return RevisaoRodada{}, err
	}
	r.US = refs.US{Projeto: r.Projeto, Ref: r.Ref}.Chave()
	if inf {
		a := AchadosRevisao{}
		if b != nil {
			a.Bloqueante = *b
		}
		if se != nil {
			a.Serio = *se
		}
		if me != nil {
			a.Menor = *me
		}
		r.Achados = &a
	}
	return r, nil
}

func colsRevisaoSQL(comTentativa bool, p string) string {
	tent := "NULL::BIGINT, NULL::BIGINT"
	if comTentativa {
		tent = p + "reserva_id, " + p + "geracao"
	}
	return p + "id, " + p + "projeto, " + p + "ref, " + p + "onda_id, " + p + "ciclo, " + p + "rodada, " + tent + ", " +
		p + "sha, " + p + "resultado, " + p + "modelo, " + p + "esforco, " + p + "familia, " +
		p + "achados_informados, " + p + "achados_bloqueante, " + p + "achados_serio, " + p + "achados_menor, " +
		p + "causa_retorno, " + p + "observacao, " + p + "registrada_em, " + p + "atualizada_em"
}

func (s *Store) colsRevisaoSQL(p string) string {
	return colsRevisaoSQL(s.ultima >= 24, p)
}

func (s *Store) lerRevisaoRodada(ctx context.Context, q querier, projeto string, ref, ciclo, rodada int) (RevisaoRodada, bool, error) {
	row := q.QueryRowContext(ctx, `SELECT `+s.colsRevisaoSQL("")+` FROM revisao_rodada WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`, projeto, ref, ciclo, rodada)
	r, err := scanRevisao(row.Scan)
	if err == sql.ErrNoRows {
		return RevisaoRodada{}, false, nil
	}
	if err != nil {
		return RevisaoRodada{}, false, err
	}
	return r, true, nil
}

func (s *Store) carregarRevisoesUS(ctx context.Context, q querier, projeto string, ref int) ([]RevisaoRodada, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+s.colsRevisaoSQL("")+` FROM revisao_rodada WHERE projeto = ? AND ref = ? ORDER BY ciclo, rodada, id`, projeto, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RevisaoRodada{}
	for rows.Next() {
		r, err := scanRevisao(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
