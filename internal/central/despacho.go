package central

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// VersaoContratoAtual é a versão do contrato de seleção de agente (2A) aceita pelo despacho 2E.
const VersaoContratoAtual = "1.0"

// ContratoDespacho representa o contrato emitido pelo seletor de agentes antes do despacho.
// Mantém compatibilidade com o esquema da etapa 2A (ex.: separacao-familias-v1) e deixa
// campos de observação prontos para conferência pós-lançamento e extensões da US #145.
type ContratoDespacho struct {
	VersaoContrato                string             `json:"versao_contrato"`
	Politica                      string             `json:"politica"`
	HashPolitica                  string             `json:"hash_politica"`
	Status                        string             `json:"status"`
	Acao                          string             `json:"acao,omitempty"`
	Onda                          string             `json:"onda,omitempty"`
	Projeto                       string             `json:"projeto"`
	US                            string             `json:"us"`
	Papel                         string             `json:"papel"`
	Rodada                        int                `json:"rodada"`
	Base                          string             `json:"base,omitempty"`
	SHA                           string             `json:"sha,omitempty"`
	EscopoAutorizacao             *EscopoAutorizacao `json:"escopo_autorizacao"`
	ExecutorFamilia               *string            `json:"executor_familia"`
	ExecutorFamilias              []string           `json:"executor_familias"`
	Escolhido                     *ModeloContrato    `json:"escolhido"`
	Observado                     *ObservadoContrato `json:"observado,omitempty"`
	Descartes                     []json.RawMessage  `json:"descartes,omitempty"`
	ProximoReavaliarEm            *string            `json:"proximo_reavaliar_em,omitempty"`
	PropagarParaOutrasUS          bool               `json:"propagar_para_outras_us"`
	BloqueiaApenasDespachoAfetado bool               `json:"bloqueia_apenas_despacho_afetado"`
}

// EscopoAutorizacao define os limites humanos de autonomia da onda no contrato de despacho.
type EscopoAutorizacao struct {
	Escopo                string   `json:"escopo"`
	AliasesAutorizados    []string `json:"aliases_autorizados"`
	ExcecaoFamilia        bool     `json:"excecao_familia"`
	ModoAutonomo          bool     `json:"modo_autonomo"`
	AcoesAutomaticas      []string `json:"acoes_automaticas,omitempty"`
	MergeAutomatico       []string `json:"merge_automatico,omitempty"`
	TransicoesAutomaticas []string `json:"transicoes_automaticas,omitempty"`
}

// ModeloContrato descreve o agente selecionado para o despacho.
type ModeloContrato struct {
	Alias   string `json:"alias,omitempty"`
	Harness string `json:"harness"`
	Modelo  string `json:"modelo"`
	Esforco string `json:"esforco,omitempty"`
	Familia string `json:"familia"`
}

// ObservadoContrato registra a conferência do modelo real após o lançamento do pane.
type ObservadoContrato struct {
	Conferido   bool    `json:"conferido"`
	Modelo      *string `json:"modelo"`
	Familia     *string `json:"familia"`
	Divergencia bool    `json:"divergencia"`
	Motivo      *string `json:"motivo"`
}

// AlvoDespacho são os parâmetros esperados pelo coordenador ao validar o contrato antes do despacho.
// Campos vazios/zero não restringem a validação; quando preenchidos, exigem correspondência explícita
// no contrato (contrato sem o campo é recusado).
type AlvoDespacho struct {
	PRURL         string `json:"pr_url,omitempty"`
	VersaoEntrega int    `json:"versao_entrega,omitempty"`
	Onda          string `json:"onda,omitempty"`
	Projeto       string `json:"projeto,omitempty"`
	US            string `json:"us,omitempty"`
	Papel         string `json:"papel,omitempty"`
	Rodada        int    `json:"rodada,omitempty"`
	SHA           string `json:"sha,omitempty"`
	AteOnda       string `json:"ate_onda,omitempty"`
}

// ResultadoValidacaoContrato resume a validação de pré-despacho de um contrato.
type ResultadoValidacaoContrato struct {
	Valido         bool   `json:"valido"`
	VersaoContrato string `json:"versao_contrato"`
	Politica       string `json:"politica"`
	Onda           string `json:"onda,omitempty"`
	Projeto        string `json:"projeto"`
	US             string `json:"us"`
	Papel          string `json:"papel"`
	Rodada         int    `json:"rodada"`
	SHA            string `json:"sha,omitempty"`
	Escopo         string `json:"escopo"`
	Harness        string `json:"harness"`
	Modelo         string `json:"modelo"`
	Esforco        string `json:"esforco,omitempty"`
	Familia        string `json:"familia"`
	ExcecaoFamilia bool   `json:"excecao_familia"`
}

// IdentidadeObservada são os dados reais observados no pane/agente lançado.
type IdentidadeObservada struct {
	PaneID  string `json:"pane_id,omitempty"`
	Harness string `json:"harness,omitempty"`
	Modelo  string `json:"modelo"`
	Esforco string `json:"esforco,omitempty"`
	Familia string `json:"familia,omitempty"`
}

// ResultadoConferenciaModelo é o resultado da conferência entre o contrato e o agente real.
type ResultadoConferenciaModelo struct {
	Conferido        bool   `json:"conferido"`
	Divergencia      bool   `json:"divergencia"`
	ReservaID        int64  `json:"reserva_id,omitempty"`
	PaneID           string `json:"pane_id,omitempty"`
	EsperadoHarness  string `json:"esperado_harness"`
	EsperadoModelo   string `json:"esperado_modelo"`
	EsperadoEsforco  string `json:"esperado_esforco,omitempty"`
	EsperadoFamilia  string `json:"esperado_familia"`
	ObservadoHarness string `json:"observado_harness,omitempty"`
	ObservadoModelo  string `json:"observado_modelo"`
	ObservadoEsforco string `json:"observado_esforco,omitempty"`
	ObservadoFamilia string `json:"observado_familia"`
	Motivo           string `json:"motivo,omitempty"`
}

// ControleDespacho é o registro persistido na Central vinculando contrato, reserva, geração e conferência.
type ControleDespacho struct {
	ID               int64   `json:"id"`
	ReservaID        int64   `json:"reserva_id"`
	Geracao          int64   `json:"geracao"`
	OndaID           int64   `json:"onda_id"`
	Projeto          string  `json:"projeto"`
	Ref              int     `json:"ref"`
	Ciclo            int     `json:"ciclo"`
	Papel            string  `json:"papel"`
	Rodada           int     `json:"rodada"`
	SHA              string  `json:"sha,omitempty"`
	Politica         string  `json:"politica"`
	HashPolitica     string  `json:"hash_politica"`
	Escopo           string  `json:"escopo"`
	ExcecaoFamilia   bool    `json:"excecao_familia"`
	EsperadoHarness  string  `json:"esperado_harness"`
	EsperadoModelo   string  `json:"esperado_modelo"`
	EsperadoEsforco  string  `json:"esperado_esforco,omitempty"`
	EsperadoFamilia  string  `json:"esperado_familia"`
	Conferido        bool    `json:"conferido"`
	Divergencia      bool    `json:"divergencia"`
	PaneObservado    *string `json:"pane_observado,omitempty"`
	ModeloObservado  *string `json:"modelo_observado,omitempty"`
	EsforcoObservado *string `json:"esforco_observado,omitempty"`
	Motivo           *string `json:"motivo,omitempty"`
	ResolvidoEm      *string `json:"resolvido_em,omitempty"`
	CriadoEm         string  `json:"criado_em"`
	AtualizadoEm     string  `json:"atualizado_em"`
}

// ParseContratoDespacho lê o JSON de um contrato de despacho.
func ParseContratoDespacho(dados []byte) (ContratoDespacho, error) {
	var c ContratoDespacho
	if err := json.Unmarshal(dados, &c); err != nil {
		return ContratoDespacho{}, uso("contrato de despacho inválido: "+err.Error(), "verifique o JSON gerado pelo seletor de agentes")
	}
	return c, nil
}

func erroContrato(code, cause, recovery string) error {
	return &output.Error{Code: code, Cause: cause, Recovery: recovery, Exit: output.ExitConflict}
}

func familiasExecutorContrato(c ContratoDespacho) []string {
	vistos := map[string]bool{}
	var out []string
	add := func(s string) {
		f := strings.ToLower(strings.TrimSpace(s))
		if f == "" || vistos[f] {
			return
		}
		vistos[f] = true
		out = append(out, f)
	}
	if c.ExecutorFamilia != nil {
		add(*c.ExecutorFamilia)
	}
	for _, f := range c.ExecutorFamilias {
		add(f)
	}
	return out
}

func normalizarRefUSContrato(projeto, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := refs.ParseUS(s); err == nil {
		if u.Projeto != "" {
			return u.Chave()
		}
		if projeto != "" {
			return refs.US{Projeto: projeto, Ref: u.Ref}.Chave()
		}
		return refs.Exibir(u.Ref)
	}
	return s
}

// ValidarContratoDespacho valida o contrato de seleção antes de reservar vaga ou lançar agente.
// Garante versão compatível do contrato, status selecionado, autorização compatível com o papel,
// consistência do modelo/família, separação de famílias na revisão independente e aderência estrita ao alvo.
func ValidarContratoDespacho(c ContratoDespacho, alvo AlvoDespacho) (ResultadoValidacaoContrato, error) {
	if strings.TrimSpace(c.VersaoContrato) != VersaoContratoAtual {
		return ResultadoValidacaoContrato{}, erroContrato(
			"contrato_incompativel",
			fmt.Sprintf("versão de contrato %q não suportada (esperada %q)", c.VersaoContrato, VersaoContratoAtual),
			"gere o contrato com um seletor compatível com a versão "+VersaoContratoAtual,
		)
	}
	if strings.TrimSpace(c.Politica) == "" {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "contrato sem política definida", "gere o contrato novamente pelo seletor")
	}
	hash := strings.TrimSpace(c.HashPolitica)
	if !strings.HasPrefix(hash, "sha256:") || len(hash) <= len("sha256:") {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "contrato sem hash_politica sha256 válido", "gere o contrato novamente pelo seletor")
	}
	if strings.TrimSpace(c.Status) != "selecionado" {
		rec := "resolva o bloqueio do seletor antes de despachar"
		if c.ProximoReavaliarEm != nil && strings.TrimSpace(*c.ProximoReavaliarEm) != "" {
			rec = "aguarde reavaliação em " + strings.TrimSpace(*c.ProximoReavaliarEm) + " ou ajuste a política"
		}
		return ResultadoValidacaoContrato{}, erroContrato(
			"contrato_nao_selecionado",
			fmt.Sprintf("contrato com status %q não autoriza despacho", c.Status),
			rec,
		)
	}
	if strings.TrimSpace(c.Projeto) == "" || strings.TrimSpace(c.US) == "" {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "contrato sem projeto ou US", "informe projeto e US no contrato")
	}
	if !contem(Papeis, c.Papel) {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", fmt.Sprintf("papel %q inválido no contrato", c.Papel), "use "+strings.Join(Papeis, ", "))
	}
	if c.Rodada < 1 {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "rodada do contrato precisa ser 1 ou mais", "corrija o número da rodada no contrato")
	}
	if c.EscopoAutorizacao == nil {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "contrato sem escopo_autorizacao", "inclua a autorização humana da onda no contrato")
	}
	nivelEscopo := nivelAutorizacao(c.EscopoAutorizacao.Escopo)
	if nivelEscopo == 0 {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", fmt.Sprintf("escopo de autorização %q inválido", c.EscopoAutorizacao.Escopo), "use plano, mr-pronta ou merge")
	}
	if (c.Papel == "implementacao" || c.Papel == "revisao") && nivelEscopo < nivelAutorizacao("mr-pronta") {
		return ResultadoValidacaoContrato{}, erroContrato(
			"autorizacao_insuficiente",
			fmt.Sprintf("escopo %q não autoriza o papel %q", c.EscopoAutorizacao.Escopo, c.Papel),
			"solicite autorização humana para mr-pronta ou merge antes de despachar",
		)
	}
	if c.Escolhido == nil {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "contrato sem bloco escolhido", "gere o contrato novamente pelo seletor")
	}
	harness := strings.TrimSpace(c.Escolhido.Harness)
	modelo := strings.TrimSpace(c.Escolhido.Modelo)
	esforco := strings.TrimSpace(c.Escolhido.Esforco)
	familia := strings.ToLower(strings.TrimSpace(c.Escolhido.Familia))
	if harness == "" || modelo == "" || familia == "" {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "escolhido precisa informar harness, modelo e familia", "verifique a seleção do agente")
	}
	if err := validarModelo("escolhido.modelo", &modelo); err != nil {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", output.AsError(err).Cause, output.AsError(err).Recovery)
	}
	if esforco != "" {
		if err := validarModelo("escolhido.esforco", &esforco); err != nil {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", output.AsError(err).Cause, output.AsError(err).Recovery)
		}
	}
	if famDerivada, ok := FamiliaDe(modelo); ok && !FamiliasEquivalentes(famDerivada.Chave, familia) {
		return ResultadoValidacaoContrato{}, erroContrato(
			"contrato_invalido",
			fmt.Sprintf("família %q diverge do modelo %q (esperada %q)", familia, modelo, famDerivada.Chave),
			"corrija o mapeamento modelo/família no contrato",
		)
	}

	// Revisão independente: exige SHA do commit revisado e impede mesma família do executor sem exceção humana explícita.
	if c.Papel == "revisao" {
		if strings.TrimSpace(c.SHA) == "" {
			return ResultadoValidacaoContrato{}, erroContrato(
				"contrato_invalido",
				"contrato de revisão exige SHA do commit revisado",
				"gere o contrato de revisão informando o SHA do commit alvo",
			)
		}
	}
	if c.Papel == "revisao" && !c.EscopoAutorizacao.ExcecaoFamilia {
		execFams := familiasExecutorContrato(c)
		if len(execFams) == 0 {
			return ResultadoValidacaoContrato{}, erroContrato(
				"violacao_separacao_familias",
				"contrato de revisão sem família do executor para comprovar revisão independente",
				"informe executor_familia/executor_familias ou registre exceção humana explícita",
			)
		}
		for _, ef := range execFams {
			if FamiliasEquivalentes(ef, familia) {
				return ResultadoValidacaoContrato{}, erroContrato(
					"violacao_separacao_familias",
					fmt.Sprintf("revisor da família %q coincide com a família do executor (%s)", familia, strings.Join(execFams, ", ")),
					"selecione um revisor de família distinta ou registre exceção humana explícita",
				)
			}
		}
	}

	// Conferência estrita contra o alvo do despacho: campo solicitado exige presença e igualdade no contrato.
	if alvo.Onda != "" {
		if strings.TrimSpace(c.Onda) == "" {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato sem onda definida (esperada %q)", alvo.Onda), "gere um contrato contendo a onda alvo")
		}
		if strings.TrimSpace(c.Onda) != strings.TrimSpace(alvo.Onda) {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato da onda %q não corresponde à onda %q", c.Onda, alvo.Onda), "gere um novo contrato para a onda atual")
		}
	}
	if alvo.Projeto != "" && strings.TrimSpace(c.Projeto) != strings.TrimSpace(alvo.Projeto) {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato do projeto %q não corresponde a %q", c.Projeto, alvo.Projeto), "gere um contrato para o projeto alvo")
	}
	if alvo.US != "" {
		esperada := normalizarRefUSContrato(c.Projeto, alvo.US)
		noContrato := normalizarRefUSContrato(c.Projeto, c.US)
		if esperada != noContrato {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato da US %q não corresponde à US %q", c.US, alvo.US), "gere um contrato para a US alvo")
		}
	}
	if alvo.Papel != "" && c.Papel != alvo.Papel {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato do papel %q não corresponde ao papel %q", c.Papel, alvo.Papel), "gere um contrato para o papel alvo")
	}
	if alvo.Rodada > 0 && c.Rodada != alvo.Rodada {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato da rodada %d não corresponde à rodada %d", c.Rodada, alvo.Rodada), "gere um contrato para a rodada atual")
	}
	if alvo.SHA != "" {
		if strings.TrimSpace(c.SHA) == "" {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato sem SHA definido (esperado %q)", alvo.SHA), "gere um contrato vinculando o SHA atual")
		}
		if !strings.EqualFold(strings.TrimSpace(c.SHA), strings.TrimSpace(alvo.SHA)) {
			return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato do SHA %q não corresponde ao SHA %q", c.SHA, alvo.SHA), "atualize o contrato para o SHA atual antes de despachar")
		}
	}
	if alvo.AteOnda != "" {
		nivelOnda := nivelAutorizacao(alvo.AteOnda)
		if nivelOnda == 0 {
			return ResultadoValidacaoContrato{}, uso(fmt.Sprintf("autorização da onda %q inválida", alvo.AteOnda), "use plano, mr-pronta ou merge")
		}
		if nivelEscopo > nivelOnda {
			return ResultadoValidacaoContrato{}, erroContrato(
				"autorizacao_insuficiente",
				fmt.Sprintf("escopo do contrato (%q) excede a autorização da onda (%q)", c.EscopoAutorizacao.Escopo, alvo.AteOnda),
				"reduza o escopo do contrato ou atualize a autorização humana da onda",
			)
		}
	}

	return ResultadoValidacaoContrato{
		Valido:         true,
		VersaoContrato: c.VersaoContrato,
		Politica:       c.Politica,
		Onda:           strings.TrimSpace(c.Onda),
		Projeto:        c.Projeto,
		US:             c.US,
		Papel:          c.Papel,
		Rodada:         c.Rodada,
		SHA:            strings.TrimSpace(c.SHA),
		Escopo:         c.EscopoAutorizacao.Escopo,
		Harness:        harness,
		Modelo:         modelo,
		Esforco:        esforco,
		Familia:        familia,
		ExcecaoFamilia: c.EscopoAutorizacao.ExcecaoFamilia,
	}, nil
}

// ConferirModeloObservado valida se a identidade (pane/harness), modelo, esforço e família reais
// observados no agente lançado correspondem ao contrato aprovado antes do despacho. Exige evidência
// mínima de identidade (pane ou harness) e, em revisão sem exceção humana, impede que o modelo real
// caia na mesma família do executor.
func ConferirModeloObservado(c ContratoDespacho, obs IdentidadeObservada) (ResultadoConferenciaModelo, error) {
	val, err := ValidarContratoDespacho(c, AlvoDespacho{})
	if err != nil {
		return ResultadoConferenciaModelo{}, err
	}
	paneObs := strings.TrimSpace(obs.PaneID)
	harnessObs := strings.TrimSpace(obs.Harness)
	if paneObs == "" && harnessObs == "" {
		return ResultadoConferenciaModelo{
			Conferido:       false,
			EsperadoHarness: val.Harness,
			EsperadoModelo:  val.Modelo,
			EsperadoEsforco: val.Esforco,
			EsperadoFamilia: val.Familia,
			Motivo:          "identidade sem evidência: informe --pane e/ou --harness observados do agente",
		}, erroContrato("identidade_sem_evidencia", "identidade sem evidência: informe pane ou harness observados", "colete pane_id e harness reais do Herdr antes de conferir")
	}
	modeloObs := strings.TrimSpace(obs.Modelo)
	if modeloObs == "" {
		return ResultadoConferenciaModelo{}, uso("modelo observado vazio", "informe o modelo real observado no agente")
	}
	esforcoObs := strings.TrimSpace(obs.Esforco)
	famObs := strings.ToLower(strings.TrimSpace(obs.Familia))
	if famDerivada, ok := FamiliaDe(modeloObs); ok {
		if famObs != "" && !FamiliasEquivalentes(famObs, famDerivada.Chave) {
			res := ResultadoConferenciaModelo{
				Conferido:        true,
				Divergencia:      true,
				PaneID:           paneObs,
				EsperadoHarness:  val.Harness,
				EsperadoModelo:   val.Modelo,
				EsperadoEsforco:  val.Esforco,
				EsperadoFamilia:  val.Familia,
				ObservadoHarness: harnessObs,
				ObservadoModelo:  modeloObs,
				ObservadoEsforco: esforcoObs,
				ObservadoFamilia: famObs,
				Motivo:           fmt.Sprintf("família observada %q diverge do modelo real %q (família %q)", famObs, modeloObs, famDerivada.Chave),
			}
			return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance novamente com o modelo contratado")
		}
		if famObs == "" {
			famObs = famDerivada.Chave
		}
	}

	res := ResultadoConferenciaModelo{
		Conferido:        true,
		PaneID:           paneObs,
		EsperadoHarness:  val.Harness,
		EsperadoModelo:   val.Modelo,
		EsperadoEsforco:  val.Esforco,
		EsperadoFamilia:  val.Familia,
		ObservadoHarness: harnessObs,
		ObservadoModelo:  modeloObs,
		ObservadoEsforco: esforcoObs,
		ObservadoFamilia: famObs,
	}

	if harnessObs != "" && !strings.EqualFold(harnessObs, val.Harness) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("harness observado %q diverge do contratado %q", harnessObs, val.Harness)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance com o harness contratado")
	}
	if !strings.EqualFold(modeloObs, val.Modelo) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("modelo observado %q diverge do contratado %q", modeloObs, val.Modelo)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente ou gere um novo contrato antes de continuar")
	}
	if val.Esforco != "" {
		if esforcoObs == "" {
			res.Divergencia = true
			res.Motivo = fmt.Sprintf("esforço observado ausente (contratado %q)", val.Esforco)
			return res, erroContrato("divergencia_modelo", res.Motivo, "confirme o esforço real do agente antes de prosseguir")
		}
		if !strings.EqualFold(esforcoObs, val.Esforco) {
			res.Divergencia = true
			res.Motivo = fmt.Sprintf("esforço observado %q diverge do contratado %q", esforcoObs, val.Esforco)
			return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance com o esforço contratado")
		}
	}
	if famObs != "" && !FamiliasEquivalentes(famObs, val.Familia) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("família observada %q diverge da contratada %q", famObs, val.Familia)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance com a família contratada")
	}
	if c.Papel == "revisao" && !c.EscopoAutorizacao.ExcecaoFamilia && famObs != "" {
		for _, ef := range familiasExecutorContrato(c) {
			if FamiliasEquivalentes(ef, famObs) {
				res.Divergencia = true
				res.Motivo = fmt.Sprintf("modelo real %q (família %q) viola separação de famílias na revisão", modeloObs, famObs)
				return res, erroContrato("violacao_separacao_familias", res.Motivo, "encerre o pane e despache revisor de família distinta")
			}
		}
	}
	return res, nil
}

// RegistrarDespacho valida o contrato contra a reserva ativa e a onda e persiste o vínculo na Central.
func (s *Store) RegistrarDespacho(ctx context.Context, coord *Coordenador, reservaID int64, c ContratoDespacho, alvo AlvoDespacho) (ControleDespacho, error) {
	if v, ok := VersaoAPIDoContexto(ctx); ok && v < APIVariantes && (alvo.PRURL != "" || alvo.VersaoEntrega != 0) {
		return ControleDespacho{}, conflito("operacao_incompativel_versao", "pr_url e versao_entrega no alvo de despacho exigem API v25", "atualize o cliente")
	}
	if reservaID <= 0 {
		return ControleDespacho{}, uso("id da reserva inválido", "informe o id de uma reserva ativa")
	}
	var out ControleDespacho
	err := s.escrever(ctx, func(tx *tx) error {
		var (
			geracao    int64
			ondaID     int64
			projeto    string
			ref        int
			estado     string
			classe     string
			venceEm    string
			papelRes   sql.NullString
			ateOnda    string
			cicloAtual int
		)
		err := tx.QueryRowContext(ctx, `
			SELECT r.geracao, r.onda_id, r.projeto, r.ref, r.estado, r.classe, r.vence_em, r.papel, o.autorizacao_ate, u.ciclo
			FROM reserva r
			JOIN onda o ON o.id = r.onda_id
			JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref
			WHERE r.id = ?`, reservaID).Scan(&geracao, &ondaID, &projeto, &ref, &estado, &classe, &venceEm, &papelRes, &ateOnda, &cicloAtual)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("reserva %d não encontrada", reservaID), "liste reservas com orq reserva listar")
		}
		if err != nil {
			return err
		}
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		if estado != ReservaAtiva {
			return erroContrato("reserva_inativa", fmt.Sprintf("reserva %d está %s", reservaID, estado), "crie uma reserva ativa antes de vincular o contrato")
		}
		if venceEm <= s.Now().UTC().Format(time.RFC3339) {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s e não pode vincular contrato", reservaID, venceEm), "reconcilie o pane e obtenha uma nova reserva")
		}

		// Confronta campos explícitos do alvo com os dados autoritativos da reserva/onda antes de completar os ausentes.
		ondaStr := strconv.FormatInt(ondaID, 10)
		usChave := refs.US{Projeto: projeto, Ref: ref}.Chave()
		if alvo.Onda != "" && strings.TrimSpace(alvo.Onda) != ondaStr {
			return erroContrato("contrato_divergente", fmt.Sprintf("alvo.onda %q diverge da onda %s da reserva %d", alvo.Onda, ondaStr, reservaID), "use a onda da reserva")
		}
		if alvo.Projeto != "" && strings.TrimSpace(alvo.Projeto) != projeto {
			return erroContrato("contrato_divergente", fmt.Sprintf("alvo.projeto %q diverge do projeto %q da reserva %d", alvo.Projeto, projeto, reservaID), "use o projeto da reserva")
		}
		if alvo.US != "" && strings.TrimSpace(alvo.US) != usChave {
			return erroContrato("contrato_divergente", fmt.Sprintf("alvo.us %q diverge da US %q da reserva %d", alvo.US, usChave, reservaID), "use a US da reserva")
		}
		if alvo.AteOnda != "" && strings.TrimSpace(alvo.AteOnda) != ateOnda {
			return erroContrato("contrato_divergente", fmt.Sprintf("alvo.ate_onda %q diverge do limite %q da onda %s", alvo.AteOnda, ateOnda, ondaStr), "use o limite da onda")
		}
		if alvo.Onda == "" {
			alvo.Onda = ondaStr
		}
		if alvo.Projeto == "" {
			alvo.Projeto = projeto
		}
		if alvo.US == "" {
			alvo.US = usChave
		}
		if alvo.Papel == "" && papelRes.Valid && papelRes.String != "" {
			alvo.Papel = papelRes.String
		}
		if alvo.AteOnda == "" {
			alvo.AteOnda = ateOnda
		}

		val, err := ValidarContratoDespacho(c, alvo)
		if err != nil {
			return err
		}
		if err := validarClasseEPapelReserva(reservaID, classe, papelRes.String, val.Papel); err != nil {
			return err
		}

		if val.Papel == "revisao" && s.ultima >= 36 {
			if alvo.PRURL != "" {
				alvo.PRURL, err = normalizarPRURL(alvo.PRURL)
				if err != nil {
					return err
				}
			}
			p := AlvoVariantes{cicloAtual, val.Rodada, alvo.PRURL, val.SHA, alvo.VersaoEntrega}
			if err := exigirVariantes(ctx, tx, usAlvo{US: refs.US{Projeto: projeto, Ref: ref}, ondaID: ondaID}, p); err != nil {
				return err
			}
			if err := conferirAlvoRevisao(ctx, tx, reservaID, nil, p); err != nil {
				return err
			}
		}
		// Se a reserva já tem contrato vinculado, revalidar é idempotente APENAS para o mesmo contrato
		// e JAMAIS limpa divergência ou conferência pendente. Trocar o contrato na mesma reserva é recusado.
		if existente, errExist := lerControleDespachoTx(ctx, tx, reservaID); errExist == nil {
			mesmoContrato := existente.Papel == val.Papel &&
				existente.Rodada == val.Rodada &&
				strings.EqualFold(existente.SHA, val.SHA) &&
				existente.Politica == val.Politica &&
				existente.HashPolitica == strings.TrimSpace(c.HashPolitica) &&
				existente.Escopo == val.Escopo &&
				existente.ExcecaoFamilia == val.ExcecaoFamilia &&
				strings.EqualFold(existente.EsperadoHarness, val.Harness) &&
				strings.EqualFold(existente.EsperadoModelo, val.Modelo) &&
				strings.EqualFold(existente.EsperadoEsforco, val.Esforco) &&
				strings.EqualFold(existente.EsperadoFamilia, val.Familia)
			if !mesmoContrato {
				return erroContrato(
					"contrato_ja_vinculado",
					fmt.Sprintf("reserva %d já possui outro contrato vinculado (%s r%d %s/%s)", reservaID, existente.Papel, existente.Rodada, existente.EsperadoHarness, existente.EsperadoModelo),
					"libere a reserva atual e crie uma nova reserva para vincular outro contrato",
				)
			}
			out = existente
			return nil
		} else if !semLinha(errExist) {
			return errExist
		}

		if err := s.verificarRodadaDisponivelParaDespachoTx(ctx, tx, projeto, ref, cicloAtual, val.Papel, val.Rodada, reservaID, alvo.PRURL); err != nil {
			return err
		}

		agora := s.agora()
		_, err = tx.ExecContext(ctx, `
			INSERT INTO despacho_controle (
				reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada, sha,
				politica, hash_politica, escopo, excecao_familia,
				esperado_harness, esperado_modelo, esperado_esforco, esperado_familia,
				conferido, divergencia, criado_em, atualizado_em
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, FALSE, FALSE, ?, ?)`,
			reservaID, geracao, ondaID, projeto, ref, cicloAtual, val.Papel, val.Rodada, val.SHA,
			val.Politica, strings.TrimSpace(c.HashPolitica), val.Escopo, val.ExcecaoFamilia,
			val.Harness, val.Modelo, val.Esforco, val.Familia, agora, agora,
		)
		if err != nil {
			return err
		}
		if val.Papel == "revisao" && s.ultima >= 36 && alvo.PRURL != "" {
			if _, err = tx.ExecContext(ctx, "UPDATE despacho_controle SET revisao_pr=?,revisao_versao=? WHERE reserva_id=?", alvo.PRURL, alvo.VersaoEntrega, reservaID); err != nil {
				return err
			}
		}
		out, err = lerControleDespachoTx(ctx, tx, reservaID)
		if err != nil {
			return err
		}
		autorNome := ""
		if coord != nil {
			autorNome = coord.Nome
		}
		return s.registrar(ctx, tx, evento{
			coordenador: autorNome,
			ondaID:      ondaID,
			projeto:     projeto,
			ref:         ref,
			tipo:        "us.despacho_validado",
			detalhe: map[string]any{
				"reserva_id": reservaID,
				"papel":      val.Papel,
				"rodada":     val.Rodada,
				"modelo":     val.Modelo,
				"familia":    val.Familia,
				"sha":        val.SHA,
			},
		})
	})
	return out, err
}

// validarClasseEPapelReserva garante que o papel do contrato é compatível com a classe e o papel da reserva.
func validarClasseEPapelReserva(reservaID int64, classe, papelReserva, papelContrato string) error {
	switch classe {
	case ClasseRevisor:
		if papelContrato != "revisao" {
			return erroContrato("contrato_divergente", fmt.Sprintf("reserva %d de classe %q não aceita contrato de papel %q", reservaID, classe, papelContrato), "use uma reserva de classe compatível com o papel")
		}
	case ClasseExecutor:
		if papelContrato != "implementacao" && papelContrato != "planejamento" {
			return erroContrato("contrato_divergente", fmt.Sprintf("reserva %d de classe %q não aceita contrato de papel %q", reservaID, classe, papelContrato), "use uma reserva de classe compatível com o papel")
		}
	case ClasseBuildPesado:
		return erroContrato("contrato_divergente", fmt.Sprintf("reserva %d de classe %q não autoriza contrato de despacho de papel %q", reservaID, classe, papelContrato), "use uma reserva de executor ou revisor")
	}
	if strings.TrimSpace(papelReserva) != "" && strings.TrimSpace(papelReserva) != papelContrato {
		return erroContrato("contrato_divergente", fmt.Sprintf("papel %q do contrato diverge do papel %q da reserva %d", papelContrato, papelReserva, reservaID), "use uma reserva do mesmo papel do contrato")
	}
	return nil
}

// conferirDespachoTx executa a conferência de identidade e modelo dentro de uma transação já aberta.
// Retorna (res, errNegocio, errDB). Quando errNegocio é uma divergência de identidade/modelo/pane,
// a divergência já fica gravada em despacho_controle e no diário, e errDB é nil para que o chamador
// faça COMMIT da invalidação antes de devolver errNegocio ao cliente.
func (s *Store) conferirDespachoTx(
	ctx context.Context,
	tx *tx,
	coord *Coordenador,
	reservaID, geracao, ondaID int64,
	projeto string,
	ref, cicloAtual int,
	classeRes, papelRes, paneVinculado, ateOnda string,
	c ContratoDespacho,
	obs IdentidadeObservada,
) (ResultadoConferenciaModelo, error, error) {
	val, err := ValidarContratoDespacho(c, AlvoDespacho{
		Onda:    strconv.FormatInt(ondaID, 10),
		Projeto: projeto,
		US:      refs.US{Projeto: projeto, Ref: ref}.Chave(),
		AteOnda: ateOnda,
	})
	if err != nil {
		return ResultadoConferenciaModelo{}, nil, err
	}
	if err := validarClasseEPapelReserva(reservaID, classeRes, papelRes, val.Papel); err != nil {
		return ResultadoConferenciaModelo{}, nil, err
	}

	if err := s.verificarRodadaDisponivelParaDespachoTx(ctx, tx, projeto, ref, cicloAtual, val.Papel, val.Rodada, reservaID); err != nil {
		return ResultadoConferenciaModelo{}, nil, err
	}

	// Se a reserva já possui contrato persistido, confere primeiro o ciclo/onda de origem e depois o contrato!
	var paneAnterior string
	if existente, errExist := lerControleDespachoTx(ctx, tx, reservaID); errExist == nil {
		if existente.Ciclo != cicloAtual || existente.OndaID != ondaID {
			return ResultadoConferenciaModelo{}, nil, erroContrato(
				"tentativa_encerrada",
				fmt.Sprintf("reserva %d pertence ao ciclo %d (onda %d), não ao ciclo atual %d (onda %d)", reservaID, existente.Ciclo, existente.OndaID, cicloAtual, ondaID),
				"libere a reserva do ciclo anterior e obtenha uma nova reserva no ciclo atual",
			)
		}
		mesmoContrato := existente.Papel == val.Papel &&
			existente.Rodada == val.Rodada &&
			strings.EqualFold(existente.SHA, val.SHA) &&
			existente.Politica == val.Politica &&
			existente.HashPolitica == strings.TrimSpace(c.HashPolitica) &&
			existente.Escopo == val.Escopo &&
			existente.ExcecaoFamilia == val.ExcecaoFamilia &&
			strings.EqualFold(existente.EsperadoHarness, val.Harness) &&
			strings.EqualFold(existente.EsperadoModelo, val.Modelo) &&
			strings.EqualFold(existente.EsperadoEsforco, val.Esforco) &&
			strings.EqualFold(existente.EsperadoFamilia, val.Familia)
		if !mesmoContrato {
			return ResultadoConferenciaModelo{}, nil, erroContrato(
				"contrato_divergente",
				fmt.Sprintf("contrato enviado (%s r%d %s/%s) diverge do contrato persistido na reserva %d (%s r%d %s/%s)",
					val.Papel, val.Rodada, val.Harness, val.Modelo,
					reservaID, existente.Papel, existente.Rodada, existente.EsperadoHarness, existente.EsperadoModelo),
				"use o contrato originalmente vinculado à reserva ou libere-a e crie uma nova reserva",
			)
		}
		if existente.Conferido && !existente.Divergencia && existente.PaneObservado != nil && strings.TrimSpace(*existente.PaneObservado) != "" {
			paneAnterior = strings.TrimSpace(*existente.PaneObservado)
		}
	} else if !semLinha(errExist) {
		return ResultadoConferenciaModelo{}, nil, errExist
	}

	res, errConf := ConferirModeloObservado(c, obs)
	res.ReservaID = reservaID
	if errConf != nil && !res.Divergencia {
		return res, nil, errConf
	}

	// Invalidação por mudança de identidade de pane: se a reserva já tem pane vinculado (ou pane
	// anteriormente conferido) e o pane observado diverge, PERSISTE a divergência invalidando a confirmação!
	paneObs := strings.TrimSpace(obs.PaneID)
	if !res.Divergencia && strings.TrimSpace(paneVinculado) != "" && paneObs != strings.TrimSpace(paneVinculado) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("pane observado %q diverge do pane %q vinculado à reserva %d", paneObs, strings.TrimSpace(paneVinculado), reservaID)
		errConf = erroContrato("divergencia_modelo", res.Motivo, "confira o pane real vinculado à reserva ou libere-a antes de prosseguir")
	}
	if !res.Divergencia && paneAnterior != "" && paneObs != "" && paneObs != paneAnterior {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("pane observado %q diverge do pane %q anteriormente conferido na reserva %d", paneObs, paneAnterior, reservaID)
		errConf = erroContrato("divergencia_modelo", res.Motivo, "reconcilie a identidade do pane antes de prosseguir")
	}

	// Uma divergência observada precisa ser persistida mesmo que a matriz esteja bloqueada.
	if !res.Divergencia && val.Papel == "revisao" && s.ultima >= 36 {
		if err := validarRetomadaRevisao(ctx, tx, usAlvo{US: refs.US{Projeto: projeto, Ref: ref}, ondaID: ondaID}, cicloAtual, val.Rodada, &reservaID, nil, &val.SHA, nil); err != nil {
			return ResultadoConferenciaModelo{}, nil, err
		}
	}
	agora := s.agora()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO despacho_controle (
			reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada, sha,
			politica, hash_politica, escopo, excecao_familia,
			esperado_harness, esperado_modelo, esperado_esforco, esperado_familia,
			conferido, divergencia, pane_observado, harness_observado, modelo_observado,
			esforco_observado, familia_observada, motivo, resolvido_em, criado_em, atualizado_em
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
		ON CONFLICT (reserva_id) DO UPDATE SET
			geracao = excluded.geracao,
			conferido = TRUE,
			divergencia = excluded.divergencia,
			pane_observado = excluded.pane_observado,
			harness_observado = excluded.harness_observado,
			modelo_observado = excluded.modelo_observado,
			esforco_observado = excluded.esforco_observado,
			familia_observada = excluded.familia_observada,
			motivo = excluded.motivo,
			resolvido_em = NULL,
			atualizado_em = excluded.atualizado_em`,
		reservaID, geracao, ondaID, projeto, ref, cicloAtual, val.Papel, val.Rodada, val.SHA,
		val.Politica, strings.TrimSpace(c.HashPolitica), val.Escopo, val.ExcecaoFamilia,
		val.Harness, val.Modelo, val.Esforco, val.Familia,
		res.Divergencia, nullStr(res.PaneID), nullStr(res.ObservadoHarness), nullStr(res.ObservadoModelo),
		nullStr(res.ObservadoEsforco), nullStr(res.ObservadoFamilia), nullStr(res.Motivo), agora, agora,
	)
	if err != nil {
		return ResultadoConferenciaModelo{}, nil, err
	}

	// Conferência positiva reconcilia divergências pendentes anteriores APENAS da mesma onda, ciclo e papel
	// (evita que uma conferência paralela de outro papel/classe limpe divergência do revisor).
	if !res.Divergencia {
		if _, err := tx.ExecContext(ctx, `
			UPDATE despacho_controle
			SET resolvido_em = ?, atualizado_em = ?
			WHERE projeto = ? AND ref = ? AND onda_id = ? AND ciclo = ? AND papel = ?
			  AND divergencia = TRUE AND resolvido_em IS NULL`,
			agora, agora, projeto, ref, ondaID, cicloAtual, val.Papel); err != nil {
			return ResultadoConferenciaModelo{}, nil, err
		}
	}

	autorNome := ""
	if coord != nil {
		autorNome = coord.Nome
	}
	tipoEv := "us.despacho_conferido"
	if res.Divergencia {
		tipoEv = "us.despacho_divergencia"
	}
	detConf := map[string]any{
		"reserva_id":       reservaID,
		"geracao":          geracao,
		"papel":            val.Papel,
		"rodada":           val.Rodada,
		"esperado_modelo":  res.EsperadoModelo,
		"observado_modelo": res.ObservadoModelo,
		"divergencia":      res.Divergencia,
		"motivo":           res.Motivo,
	}
	if p := strings.TrimSpace(res.PaneID); p != "" {
		detConf["pane"] = p
	}
	if err := s.registrar(ctx, tx, evento{
		coordenador: autorNome,
		ondaID:      ondaID,
		projeto:     projeto,
		ref:         ref,
		tipo:        tipoEv,
		detalhe:     detConf,
	}); err != nil {
		return ResultadoConferenciaModelo{}, nil, err
	}
	return res, errConf, nil
}

// RegistrarConferenciaDespacho confere a identidade e o modelo real contra o contrato persistido
// da reserva e grava o resultado na Central. Rejeita tentativa de trocar o contrato na conferência.
// Divergências (inclusive de pane) ficam gravadas (commitadas) e bloqueiam transições posteriores
// até reconciliação positiva válida.
func (s *Store) RegistrarConferenciaDespacho(ctx context.Context, coord *Coordenador, reservaID int64, c ContratoDespacho, obs IdentidadeObservada) (ResultadoConferenciaModelo, error) {
	if reservaID <= 0 {
		return ResultadoConferenciaModelo{}, uso("id da reserva inválido", "informe o id de uma reserva ativa")
	}

	var (
		res     ResultadoConferenciaModelo
		errConf error
	)
	errDB := s.escrever(ctx, func(tx *tx) error {
		var (
			geracao    int64
			ondaID     int64
			projeto    string
			ref        int
			estado     string
			classe     string
			venceEm    string
			papelRes   sql.NullString
			paneRes    sql.NullString
			ateOnda    string
			cicloAtual int
		)
		err := tx.QueryRowContext(ctx, `
			SELECT r.geracao, r.onda_id, r.projeto, r.ref, r.estado, r.classe, r.vence_em, r.papel, r.pane_id, o.autorizacao_ate, u.ciclo
			FROM reserva r
			JOIN onda o ON o.id = r.onda_id
			JOIN us u ON u.projeto = r.projeto AND u.ref = r.ref
			WHERE r.id = ?`, reservaID).Scan(&geracao, &ondaID, &projeto, &ref, &estado, &classe, &venceEm, &papelRes, &paneRes, &ateOnda, &cicloAtual)
		if semLinha(err) {
			return naoEncontrado(fmt.Sprintf("reserva %d não encontrada", reservaID), "liste reservas com orq reserva listar")
		}
		if err != nil {
			return err
		}
		if err := operarOnda(ctx, tx, ondaID); err != nil {
			return err
		}
		if estado != ReservaAtiva {
			return erroContrato("reserva_inativa", fmt.Sprintf("reserva %d está %s", reservaID, estado), "crie uma reserva ativa antes de conferir o modelo")
		}
		if venceEm <= s.Now().UTC().Format(time.RFC3339) {
			return conflito(CodigoReservaExpirada, fmt.Sprintf("reserva %d venceu em %s e não pode produzir conferência", reservaID, venceEm), "reconcilie o pane e obtenha uma nova reserva")
		}
		var errTx error
		res, errConf, errTx = s.conferirDespachoTx(ctx, tx, coord, reservaID, geracao, ondaID, projeto, ref, cicloAtual, classe, papelRes.String, paneRes.String, ateOnda, c, obs)
		return errTx
	})
	if errDB != nil {
		return ResultadoConferenciaModelo{}, errDB
	}
	return res, errConf
}

func lerControleDespachoTx(ctx context.Context, q querier, reservaID int64) (ControleDespacho, error) {
	var d ControleDespacho
	err := q.QueryRowContext(ctx, `
		SELECT id, reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada, sha,
			politica, hash_politica, escopo, excecao_familia,
			esperado_harness, esperado_modelo, esperado_esforco, esperado_familia,
			conferido, divergencia, pane_observado, modelo_observado, esforco_observado, motivo, resolvido_em,
			criado_em, atualizado_em
		FROM despacho_controle WHERE reserva_id = ?`, reservaID).Scan(
		&d.ID, &d.ReservaID, &d.Geracao, &d.OndaID, &d.Projeto, &d.Ref, &d.Ciclo, &d.Papel, &d.Rodada, &d.SHA,
		&d.Politica, &d.HashPolitica, &d.Escopo, &d.ExcecaoFamilia,
		&d.EsperadoHarness, &d.EsperadoModelo, &d.EsperadoEsforco, &d.EsperadoFamilia,
		&d.Conferido, &d.Divergencia, &d.PaneObservado, &d.ModeloObservado, &d.EsforcoObservado, &d.Motivo, &d.ResolvidoEm,
		&d.CriadoEm, &d.AtualizadoEm,
	)
	return d, err
}

// evidenciaDaTentativa separa as duas perguntas que a conferência da tentativa (reserva, geração)
// responde: se ela foi confirmada (conferida, sem divergência e na geração vigente) e se essa
// confirmação traz o pane da execução. Confirmada limita o que qualquer entrega da tentativa pode
// declarar (modelo, família e esforço); só a confirmação com pane prova a execução e permite
// preencher campos omitidos ou aprovar.
func evidenciaDaTentativa(dc ControleDespacho, genAtiva int64) (confirmada, comPane bool) {
	confirmada = dc.Conferido && !dc.Divergencia && dc.Geracao == genAtiva
	comPane = confirmada && dc.PaneObservado != nil && strings.TrimSpace(*dc.PaneObservado) != ""
	return confirmada, comPane
}

func controleConferidoPositivamente(dc ControleDespacho, genAtiva int64) bool {
	_, comPane := evidenciaDaTentativa(dc, genAtiva)
	return comPane
}

// identidadeConferidaComPane devolve o par (modelo, esforço) que a conferência com pane da tentativa
// prova — o mesmo que preenche campos omitidos numa entrega (validarIdentidadeEfetivaControle) —
// ou ok=false sem essa prova. O esforço é o contratado, senão o observado, senão nulo.
func identidadeConferidaComPane(dc ControleDespacho, genAtiva int64) (modelo, esforco *string, ok bool) {
	if _, comPane := evidenciaDaTentativa(dc, genAtiva); !comPane {
		return nil, nil, false
	}
	m := dc.EsperadoModelo
	modelo = &m
	if e := strings.TrimSpace(dc.EsperadoEsforco); e != "" {
		esforco = &e
	} else if dc.EsforcoObservado != nil && strings.TrimSpace(*dc.EsforcoObservado) != "" {
		e := strings.TrimSpace(*dc.EsforcoObservado)
		esforco = &e
	}
	return modelo, esforco, true
}

// verificarBloqueioDivergenciaUS bloqueia operações de avanço quando há divergência de modelo/identidade
// registrada e ainda não reconciliada para a US, ou quando existe reserva ativa com contrato vinculado
// ainda sem conferência positiva.
func (s *Store) verificarBloqueioDivergenciaUS(ctx context.Context, q querier, projeto string, ref int) error {
	if s.ultima < 24 {
		return nil
	}
	var (
		reservaID int64
		motivo    sql.NullString
	)
	err := q.QueryRowContext(ctx, `
		SELECT reserva_id, motivo
		FROM despacho_controle
		WHERE projeto = ? AND ref = ? AND divergencia = TRUE AND resolvido_em IS NULL
		ORDER BY id DESC LIMIT 1`, projeto, ref).Scan(&reservaID, &motivo)
	if err == nil {
		msg := fmt.Sprintf("US %s/%d bloqueada por divergência de identidade/modelo na reserva %d", projeto, ref, reservaID)
		if motivo.Valid && motivo.String != "" {
			msg += ": " + motivo.String
		}
		return erroContrato("divergencia_modelo", msg, "encerre o pane divergente e registre conferência positiva antes de prosseguir")
	}
	if !semLinha(err) {
		return err
	}
	// Bloqueia avanço se houver reserva ativa da US com contrato vinculado ainda não conferido.
	var resPendente int64
	err = q.QueryRowContext(ctx, `
		SELECT dc.reserva_id
		FROM despacho_controle dc
		JOIN reserva r ON r.id = dc.reserva_id
		WHERE dc.projeto = ? AND dc.ref = ? AND r.estado = ? AND dc.conferido = FALSE
		ORDER BY dc.id DESC LIMIT 1`, projeto, ref, ReservaAtiva).Scan(&resPendente)
	if err == nil {
		return erroContrato("conferencia_pendente", fmt.Sprintf("US %s/%d possui reserva ativa %d com contrato validado sem conferência do modelo real", projeto, ref, resPendente), "rode `orq despacho conferir --reserva ...` antes de prosseguir")
	}
	if !semLinha(err) {
		return err
	}
	return nil
}

// despachoEfetivamenteAutorizadoTx unifica a verificação de autorização de despacho na mesma
// transação para intervenções técnicas (redesenho e troca de executor):
//  1. aplica integralmente verificarBloqueioDivergenciaUS (bloqueia tanto divergência aberta
//     quanto reserva ativa com contrato ainda aguardando conferência positiva);
//  2. seleciona apenas contrato sem divergência (divergencia = FALSE) para (projeto, ref, ciclo, papel)
//     na rodada exata (rodadaExata=true) ou até a rodada (rodadaExata=false), usando exclusivamente
//     (esperado_modelo, esperado_familia) como identidade autorizada.
func (s *Store) despachoEfetivamenteAutorizadoTx(ctx context.Context, q querier, projeto string, ref, ciclo int, papel string, rodada int, rodadaExata bool) (ControleDespacho, bool, error) {
	if err := s.verificarBloqueioDivergenciaUS(ctx, q, projeto, ref); err != nil {
		return ControleDespacho{}, false, err
	}
	if s.ultima < 24 {
		return ControleDespacho{}, false, nil
	}
	condRod := "rodada <= ?"
	if rodadaExata {
		condRod = "rodada = ?"
	}
	var d ControleDespacho
	err := q.QueryRowContext(ctx, `
		SELECT id, reserva_id, geracao, onda_id, projeto, ref, ciclo, papel, rodada, sha,
			politica, hash_politica, escopo, excecao_familia,
			esperado_harness, esperado_modelo, esperado_esforco, esperado_familia,
			conferido, divergencia, pane_observado, modelo_observado, esforco_observado, motivo, resolvido_em,
			criado_em, atualizado_em
		FROM despacho_controle
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND papel = ? AND `+condRod+` AND divergencia = FALSE
		ORDER BY rodada DESC, id DESC LIMIT 1`,
		projeto, ref, ciclo, papel, rodada).Scan(
		&d.ID, &d.ReservaID, &d.Geracao, &d.OndaID, &d.Projeto, &d.Ref, &d.Ciclo, &d.Papel, &d.Rodada, &d.SHA,
		&d.Politica, &d.HashPolitica, &d.Escopo, &d.ExcecaoFamilia,
		&d.EsperadoHarness, &d.EsperadoModelo, &d.EsperadoEsforco, &d.EsperadoFamilia,
		&d.Conferido, &d.Divergencia, &d.PaneObservado, &d.ModeloObservado, &d.EsforcoObservado, &d.Motivo, &d.ResolvidoEm,
		&d.CriadoEm, &d.AtualizadoEm,
	)
	if semLinha(err) {
		return ControleDespacho{}, false, nil
	}
	if err != nil {
		return ControleDespacho{}, false, err
	}
	return d, true, nil
}

// validarIdentidadeEfetivaControle confere separadamente modelo, família e esforço declarados contra
// a conferência confirmada da tentativa (dc). Com preencher (conferência com pane), completa os
// campos omitidos a partir dela; sem preencher (conferência sem pane), só recusa o que contradiz a
// evidência e deixa os omitidos nulos, sem atribuir a entrega ao modelo conferido.
func validarIdentidadeEfetivaControle(
	dc ControleDespacho,
	modelo, esforco, familia *string,
	contexto string,
	preencher bool,
) (*string, *string, *string, error) {
	if modelo == nil || strings.TrimSpace(*modelo) == "" {
		if preencher {
			m := dc.EsperadoModelo
			modelo = &m
		} else {
			modelo = nil
		}
	} else if !strings.EqualFold(strings.TrimSpace(*modelo), dc.EsperadoModelo) {
		return modelo, esforco, familia, erroContrato(
			"divergencia_modelo",
			fmt.Sprintf("modelo efetivo %q %s diverge do modelo %q conferido no contrato de revisão", *modelo, contexto, dc.EsperadoModelo),
			"registre a operação com o modelo efetivamente conferido na rodada",
		)
	}
	if (familia == nil || strings.TrimSpace(*familia) == "") && modelo != nil {
		if f, ok := FamiliaDe(*modelo); ok {
			ch := f.Chave
			familia = &ch
		} else if dc.EsperadoFamilia != "" {
			f := dc.EsperadoFamilia
			familia = &f
		}
	}
	if dc.EsperadoFamilia != "" && familia != nil && strings.TrimSpace(*familia) != "" &&
		!FamiliasEquivalentes(*familia, dc.EsperadoFamilia) {
		return modelo, esforco, familia, erroContrato(
			"divergencia_modelo",
			fmt.Sprintf("família efetiva %q %s diverge da família %q conferida no contrato de revisão", *familia, contexto, dc.EsperadoFamilia),
			"registre a operação com a família efetivamente conferida na rodada",
		)
	}
	esfRef := strings.TrimSpace(dc.EsperadoEsforco)
	if esfRef == "" && dc.EsforcoObservado != nil {
		esfRef = strings.TrimSpace(*dc.EsforcoObservado)
	}
	if esforco == nil || strings.TrimSpace(*esforco) == "" {
		esforco = nil
		if preencher && esfRef != "" {
			e := esfRef
			esforco = &e
		}
	} else if esfRef != "" && !strings.EqualFold(strings.TrimSpace(*esforco), esfRef) {
		return modelo, esforco, familia, erroContrato(
			"divergencia_modelo",
			fmt.Sprintf("esforço efetivo %q %s diverge do esforço %q conferido na tentativa", *esforco, contexto, esfRef),
			"registre a operação com o esforço efetivamente conferido na rodada",
		)
	}
	return modelo, esforco, familia, nil
}

// verificarRodadaDisponivelParaDespachoTx antecipa, no momento do despacho/conferência de revisão,
// que uma rodada já decidida (ex.: após falhou, devolvida, bloqueada ou aprovada por outra reserva)
// não pode ser reutilizada por nova tentativa — exigindo abertura da próxima rodada.
func (s *Store) verificarRodadaDisponivelParaDespachoTx(ctx context.Context, q querier, projeto string, ref, ciclo int, papel string, rodada int, reservaID int64, urls ...string) error {
	if s.ultima < 24 || papel != "revisao" || rodada < 1 {
		return nil
	}
	var (
		resultado string
		prodResID sql.NullInt64
	)
	err := q.QueryRowContext(ctx, `
		SELECT resultado, reserva_id
		FROM revisao_rodada
		WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada = ?`,
		projeto, ref, ciclo, rodada).Scan(&resultado, &prodResID)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.ultima >= 36 {
		var pr string
		if len(urls) > 0 {
			pr = urls[0]
		} else if e := q.QueryRowContext(ctx, "SELECT coalesce(revisao_pr,'') FROM despacho_controle WHERE reserva_id=?", reservaID).Scan(&pr); e != nil && !semLinha(e) {
			return e
		}
		if pr != "" {
			rows, e := q.QueryContext(ctx, "SELECT pr_url FROM transicao_execucao WHERE projeto=? AND ref=? AND ciclo=? AND rodada=? AND origem_etapa='revisao'", projeto, ref, ciclo, rodada)
			if e != nil {
				return e
			}
			defer rows.Close()
			outra := false
			for rows.Next() {
				var url string
				if e = rows.Scan(&url); e != nil {
					return e
				}
				id, e := refs.IdentidadePR(url)
				if e != nil || id == pr {
					outra = false
					break
				}
				outra = true
			}
			if e = rows.Err(); e != nil {
				return e
			}
			if outra {
				return nil
			}
		}
	}
	if prodResID.Valid && prodResID.Int64 == reservaID {
		return nil
	}
	return erroContrato(
		"rodada_ja_decidida",
		fmt.Sprintf("rodada %d de %s/%d (ciclo %d) já possui resultado %q registrado pela tentativa anterior; abra a rodada %d para nova tentativa", rodada, projeto, ref, ciclo, resultado, rodada+1),
		fmt.Sprintf("incremente --rodada para %d ao despachar nova revisão após %s", rodada+1, resultado),
	)
}

// verificarCorrecaoHistoricaRevisao garante que --corrigir-historico só altere uma rodada
// histórica já existente e encerrada, preservando o produtor original (nunca cria aprovação em
// tentativa ativa nem troca a reserva/geração produtora do registro histórico).
func (s *Store) verificarCorrecaoHistoricaRevisao(ctx context.Context, q querier, projeto string, ref, ciclo, rodada int, achou bool, existente RevisaoRodada, reservaID, geracao *int64) error {
	if !achou {
		return uso(
			fmt.Sprintf("--corrigir-historico só pode alterar uma rodada histórica já registrada e encerrada (%s/%d c%d r%d ainda não existe)", projeto, ref, ciclo, rodada),
			"remova --corrigir-historico para registrar uma nova rodada",
		)
	}
	if reservaID != nil && existente.ReservaID != nil && *reservaID != *existente.ReservaID {
		return uso(
			fmt.Sprintf("--corrigir-historico não pode alterar a reserva produtora da rodada %d (original %d, informado %d)", rodada, *existente.ReservaID, *reservaID),
			"omita --reserva ou informe a reserva produtora original ao corrigir o conteúdo histórico",
		)
	}
	if geracao != nil && existente.Geracao != nil && *geracao != *existente.Geracao {
		return uso(
			fmt.Sprintf("--corrigir-historico não pode alterar a geração produtora da rodada %d (original %d, informado %d)", rodada, *existente.Geracao, *geracao),
			"omita --geracao ou informe a geração produtora original ao corrigir o conteúdo histórico",
		)
	}
	if s.ultima < 24 {
		return nil
	}
	var ativa bool
	if err := q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM despacho_controle dc
			JOIN reserva r ON r.id = dc.reserva_id
			WHERE dc.projeto = ? AND dc.ref = ? AND dc.ciclo = ? AND dc.papel = 'revisao'
			  AND dc.rodada = ? AND r.estado = ?
		)`, projeto, ref, ciclo, rodada, ReservaAtiva).Scan(&ativa); err != nil {
		return err
	}
	if ativa {
		return erroContrato(
			"tentativa_ativa",
			fmt.Sprintf("rodada %d de %s/%d (ciclo %d) ainda pertence a uma tentativa ativa de revisão; --corrigir-historico só se aplica a rodadas encerradas", rodada, projeto, ref, ciclo),
			"conclua a tentativa ativa ou envie a entrega normal sem --corrigir-historico",
		)
	}
	return nil
}

// verificarTentativaAtivaNaoDivergente impede que uma entrega carregando reserva/geração/pane de
// outra tentativa (ex.: geração antiga em corrida concorrente) seja aceita como idempotente quando
// já existe outra reserva ativa de revisão para a US. Em US legada sem controle 2E, pane isolado
// não é tratado como identificador de tentativa.
func (s *Store) verificarTentativaAtivaNaoDivergente(
	ctx context.Context,
	q querier,
	projeto string,
	ref int,
	reservaID, geracao *int64,
	pane *string,
) error {
	if s.ultima < 24 {
		return nil
	}
	temID := reservaID != nil || geracao != nil
	if !temID && (pane == nil || strings.TrimSpace(*pane) == "") {
		return nil
	}
	var (
		resAtivaID  int64
		resAtivaGen int64
		resAtivaPn  sql.NullString
	)
	err := q.QueryRowContext(ctx, `
		SELECT id, geracao, pane_id
		FROM reserva
		WHERE projeto = ? AND ref = ? AND classe = ? AND estado = ?
		ORDER BY id DESC LIMIT 1`, projeto, ref, ClasseRevisor, ReservaAtiva).Scan(&resAtivaID, &resAtivaGen, &resAtivaPn)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if reservaID != nil && *reservaID != resAtivaID {
		return erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega da reserva %d não corresponde à reserva ativa de revisão %d", *reservaID, resAtivaID),
			"descarte a resposta da tentativa anterior e aguarde a tentativa vigente",
		)
	}
	if geracao != nil && *geracao != resAtivaGen {
		return erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega da geração %d não corresponde à geração ativa %d da reserva %d", *geracao, resAtivaGen, resAtivaID),
			"descarte a resposta da geração anterior e aguarde a tentativa vigente",
		)
	}
	if pane != nil && strings.TrimSpace(*pane) != "" && resAtivaPn.Valid && strings.TrimSpace(resAtivaPn.String) != "" &&
		strings.TrimSpace(*pane) != strings.TrimSpace(resAtivaPn.String) {
		return erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega do pane %q não corresponde ao pane ativo %q da reserva %d", strings.TrimSpace(*pane), strings.TrimSpace(resAtivaPn.String), resAtivaID),
			"descarte a resposta do pane anterior e aguarde a tentativa vigente",
		)
	}
	return nil
}

// verificarEntregaRevisao garante, na mesma transação de RegistrarRevisao (quando não é correção
// histórica), o vínculo estrito da entrega à tentativa produtora vigente:
//   - se reserva_id/geracao/pane foram informados, devem bater com a reserva ativa de revisão;
//   - se a US está sob controle 2E de revisão (despacho_controle), exige reserva ativa de revisão
//     (nunca reutiliza controle de reserva já liberada para aceitar primeira entrega);
//   - para aprovação sob controle 2E, exige reserva_id e geracao da tentativa vigente, conferência
//     positiva sem divergência, rodada/ciclo/pane/SHA obrigatórios e identidade efetiva (modelo,
//     família e esforço resolvidos separadamente após herança).
func (s *Store) verificarEntregaRevisao(
	ctx context.Context,
	q querier,
	projeto string,
	ref int,
	ondaID int64,
	cicloAtual, ciclo, rodada int,
	resultado string,
	reservaID, geracao *int64,
	pane, sha, modelo, esforco, familia *string,
) (*string, *string, *string, error) {
	if s.ultima < 24 {
		return modelo, esforco, familia, nil
	}
	if ciclo > cicloAtual {
		return modelo, esforco, familia, erroContrato(
			"contrato_divergente",
			fmt.Sprintf("ciclo %d ainda não foi aberto para %s/%d (ciclo atual %d)", ciclo, projeto, ref, cicloAtual),
			fmt.Sprintf("registre a revisão no ciclo atual (%d)", cicloAtual),
		)
	}
	if resultado == "aprovada" {
		if err := s.verificarBloqueioDivergenciaUS(ctx, q, projeto, ref); err != nil {
			return modelo, esforco, familia, err
		}
	}
	var temControleRev bool
	if err := q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM despacho_controle
			WHERE projeto = ? AND ref = ? AND papel = 'revisao'
		)`, projeto, ref).Scan(&temControleRev); err != nil {
		return modelo, esforco, familia, err
	}
	temIdTentativa := reservaID != nil || geracao != nil
	if !temControleRev && !temIdTentativa {
		return modelo, esforco, familia, nil
	}

	// Carrega a reserva ativa de revisão da US com validade e onda.
	var (
		resAtivaID   int64
		resAtivaGen  int64
		resAtivaOnda int64
		resAtivaVenc string
		resAtivaPn   sql.NullString
		temResAtiva  bool
	)
	errRes := q.QueryRowContext(ctx, `
		SELECT id, geracao, onda_id, vence_em, pane_id
		FROM reserva
		WHERE projeto = ? AND ref = ? AND classe = ? AND estado = ?
		ORDER BY id DESC LIMIT 1`, projeto, ref, ClasseRevisor, ReservaAtiva).Scan(&resAtivaID, &resAtivaGen, &resAtivaOnda, &resAtivaVenc, &resAtivaPn)
	if errRes == nil {
		temResAtiva = true
	} else if !semLinha(errRes) {
		return modelo, esforco, familia, errRes
	}

	if !temResAtiva {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("não há reserva ativa de revisão para %s/%d (ciclo %d, rodada %d); entrega após liberação/encerramento da tentativa é recusada", projeto, ref, ciclo, rodada),
			"obtenha e confira uma nova reserva de revisão antes de registrar a entrega",
		)
	}

	// Confere a identidade da tentativa produtora informada na entrega contra a reserva ativa.
	if reservaID != nil && *reservaID != resAtivaID {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega da reserva %d não corresponde à reserva ativa de revisão %d", *reservaID, resAtivaID),
			"descarte a resposta da tentativa anterior e aguarde a tentativa vigente",
		)
	}
	if geracao != nil && *geracao != resAtivaGen {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega da geração %d não corresponde à geração ativa %d da reserva %d", *geracao, resAtivaGen, resAtivaID),
			"descarte a resposta da geração anterior e aguarde a tentativa vigente",
		)
	}
	agoraStr := s.Now().UTC().Format(time.RFC3339)
	if resAtivaVenc <= agoraStr {
		return modelo, esforco, familia, conflito(
			CodigoReservaExpirada,
			fmt.Sprintf("reserva %d venceu em %s e não pode autorizar entrega", resAtivaID, resAtivaVenc),
			"reconcilie o pane e obtenha uma nova reserva antes de entregar",
		)
	}
	if resAtivaOnda != ondaID {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("reserva ativa %d pertence à onda %d, não à onda atual %d da US", resAtivaID, resAtivaOnda, ondaID),
			"obtenha uma reserva na onda atual da US",
		)
	}
	if pane != nil && strings.TrimSpace(*pane) != "" && resAtivaPn.Valid && strings.TrimSpace(resAtivaPn.String) != "" &&
		strings.TrimSpace(*pane) != strings.TrimSpace(resAtivaPn.String) {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega do pane %q não corresponde ao pane ativo %q da reserva %d", strings.TrimSpace(*pane), strings.TrimSpace(resAtivaPn.String), resAtivaID),
			"descarte a resposta do pane anterior e aguarde a tentativa vigente",
		)
	}

	// Sob controle 2E OU quando há identificação explícita de tentativa (--reserva/--geracao),
	// TODOS os resultados (inclusive na primeira revisão) exigem o par completo, contrato vinculado
	// e coerência de escopo/SHA!
	if reservaID == nil || geracao == nil {
		return modelo, esforco, familia, erroContrato(
			"tentativa_obrigatoria",
			fmt.Sprintf("entrega da rodada %d (%s) exige identificar o par completo da tentativa produtora (--reserva e --geracao)", rodada, resultado),
			fmt.Sprintf("informe --reserva %d --geracao %d (e --pane se aplicável), ou registre primeiro com `orq us revisao ... --reserva %d --geracao %d` e conclua com `orq us status ... done`", resAtivaID, resAtivaGen, resAtivaID, resAtivaGen),
		)
	}

	dc, errRes := lerControleDespachoTx(ctx, q, resAtivaID)
	if semLinha(errRes) {
		return modelo, esforco, familia, erroContrato(
			"contrato_divergente",
			fmt.Sprintf("reserva ativa de revisão %d sem contrato vinculado para registrar rodada %d (%s)", resAtivaID, rodada, resultado),
			"valide e confira o contrato de revisão na reserva ativa antes de entregar o resultado",
		)
	}
	if errRes != nil {
		return modelo, esforco, familia, errRes
	}
	if dc.Ciclo != cicloAtual || dc.OndaID != ondaID {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("reserva %d pertence ao ciclo %d (onda %d), não ao ciclo atual %d (onda %d)", resAtivaID, dc.Ciclo, dc.OndaID, cicloAtual, ondaID),
			"obtenha e confira uma nova reserva para o ciclo atual",
		)
	}
	if pane != nil && strings.TrimSpace(*pane) != "" && dc.PaneObservado != nil && strings.TrimSpace(*dc.PaneObservado) != "" &&
		strings.TrimSpace(*pane) != strings.TrimSpace(*dc.PaneObservado) {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega do pane %q diverge do pane conferido %q na reserva %d", strings.TrimSpace(*pane), strings.TrimSpace(*dc.PaneObservado), resAtivaID),
			"descarte a resposta do pane divergente e aguarde a tentativa vigente",
		)
	}
	if dc.Rodada != rodada || dc.Ciclo != ciclo {
		return modelo, esforco, familia, erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("entrega da rodada %d (ciclo %d) diverge da tentativa vigente na reserva %d (rodada %d, ciclo %d)", rodada, ciclo, resAtivaID, dc.Rodada, dc.Ciclo),
			"registre a entrega apenas na rodada vigente ou use --corrigir-historico para rodada já encerrada",
		)
	}
	// Confronta SHA contra dc.SHA em TODOS os resultados controlados quando informado (e obrigatório em aprovada).
	if strings.TrimSpace(dc.SHA) != "" && sha != nil && strings.TrimSpace(*sha) != "" &&
		!strings.EqualFold(strings.TrimSpace(*sha), strings.TrimSpace(dc.SHA)) {
		return modelo, esforco, familia, erroContrato(
			"contrato_divergente",
			fmt.Sprintf("entrega da rodada %d (%s) com SHA %q diverge do SHA %q conferido no contrato de revisão", rodada, resultado, strings.TrimSpace(*sha), dc.SHA),
			"entregue apenas o SHA conferido no contrato da rodada atual",
		)
	}
	if resultado != "aprovada" {
		confirmada, comPane := evidenciaDaTentativa(dc, resAtivaGen)
		if !confirmada {
			// Sem conferência confirmada (pendente ou divergente): preserva a declaração e a ausência
			// de modelo/esforço para não atribuir falhas ou devoluções ao modelo apenas previsto.
			if familia == nil || strings.TrimSpace(*familia) == "" {
				if modelo != nil && strings.TrimSpace(*modelo) != "" {
					if f, ok := FamiliaDe(*modelo); ok {
						ch := f.Chave
						familia = &ch
					}
				}
			}
			return modelo, esforco, familia, nil
		}
		// Com conferência confirmada, com ou sem pane, exige compatibilidade com o produtor conferido;
		// só a conferência com pane resolve campos omitidos a partir dele (B1 R14).
		return validarIdentidadeEfetivaControle(dc, modelo, esforco, familia, fmt.Sprintf("na revisão (%s)", resultado), comPane)
	}

	if dc.Divergencia || !dc.Conferido {
		return modelo, esforco, familia, erroContrato("divergencia_modelo", fmt.Sprintf("reserva ativa de revisão %d sem conferência positiva válida", resAtivaID), "confira a identidade real antes de aprovar")
	}
	if dc.Geracao != resAtivaGen {
		return modelo, esforco, familia, erroContrato("divergencia_modelo", fmt.Sprintf("geração %d da reserva ativa diverge da geração %d conferida", resAtivaGen, dc.Geracao), "reconferir a reserva vigente antes de aprovar")
	}
	// Prova suficiente de execução para aprovação: pane comprovado na conferência E vinculado na reserva!
	if dc.PaneObservado == nil || strings.TrimSpace(*dc.PaneObservado) == "" || !resAtivaPn.Valid || strings.TrimSpace(resAtivaPn.String) == "" {
		return modelo, esforco, familia, erroContrato(
			"conferencia_pendente",
			fmt.Sprintf("aprovação na reserva %d exige pane de execução comprovado na reserva e na conferência", resAtivaID),
			"vincule e confira o pane real da execução via `orq reserva renovar --pane ... --contrato ...` antes de aprovar",
		)
	}
	if strings.TrimSpace(*dc.PaneObservado) != strings.TrimSpace(resAtivaPn.String) {
		return modelo, esforco, familia, erroContrato(
			"divergencia_modelo",
			fmt.Sprintf("pane %q da reserva ativa diverge do pane conferido %q", resAtivaPn.String, derefStr(dc.PaneObservado)),
			"reconferir o pane real antes de aprovar",
		)
	}

	// Conferir SHA obrigatório.
	shaAprov := ""
	if sha != nil {
		shaAprov = strings.TrimSpace(*sha)
	}
	if strings.TrimSpace(dc.SHA) == "" || shaAprov == "" || !strings.EqualFold(shaAprov, strings.TrimSpace(dc.SHA)) {
		return modelo, esforco, familia, erroContrato(
			"contrato_divergente",
			fmt.Sprintf("aprovação da rodada %d com SHA %q diverge do SHA %q conferido no contrato de revisão", rodada, shaAprov, dc.SHA),
			"aprove apenas o SHA conferido ou valide e confira um novo contrato para o SHA atual",
		)
	}

	// Conferir pane atual da US (se em status rev e pane preenchido).
	var usStatus string
	var usPane sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT status, pane_id FROM us WHERE projeto = ? AND ref = ?`, projeto, ref).Scan(&usStatus, &usPane); err == nil {
		if usStatus == "rev" && usPane.Valid && strings.TrimSpace(usPane.String) != "" &&
			dc.PaneObservado != nil && strings.TrimSpace(*dc.PaneObservado) != "" &&
			strings.TrimSpace(usPane.String) != strings.TrimSpace(*dc.PaneObservado) {
			return modelo, esforco, familia, erroContrato(
				"divergencia_modelo",
				fmt.Sprintf("pane atual da US (%q) diverge do pane conferido (%q) na revisão", usPane.String, *dc.PaneObservado),
				"reconcilie o pane da US com a identidade conferida antes de aprovar",
			)
		}
	}

	// Conferir identidade efetiva (modelo, família e esforço resolvidos separadamente após herança).
	return validarIdentidadeEfetivaControle(dc, modelo, esforco, familia, "na aprovação", true)
}

// verificarTentativaEncerradaRevisao impede que qualquer alteração (de resultado, SHA, achados,
// causa de retorno, observação ou identidade) reescreva uma rodada já gravada cuja tentativa
// produtora foi encerrada (reserva do registro não ativa ou rodada superada), exceto sob
// --corrigir-historico explícito. Quando o registro possui vínculo próprio (reserva_id/geracao),
// o encerramento é determinado por essa tentativa — sem confundir com gerações anteriores liberadas.
func (s *Store) verificarTentativaEncerradaRevisao(ctx context.Context, q querier, existente RevisaoRodada) error {
	if s.ultima < 24 {
		return nil
	}
	var superada bool
	if err := q.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM despacho_controle
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND papel = 'revisao' AND rodada > ?
		) OR EXISTS(
			SELECT 1 FROM revisao_rodada
			WHERE projeto = ? AND ref = ? AND ciclo = ? AND rodada > ?
		)`, existente.Projeto, existente.Ref, existente.Ciclo, existente.Rodada,
		existente.Projeto, existente.Ref, existente.Ciclo, existente.Rodada).Scan(&superada); err != nil {
		return err
	}
	var encerrada bool
	if superada {
		encerrada = true
	} else if existente.ReservaID != nil {
		var estado string
		var geracao int64
		err := q.QueryRowContext(ctx, `SELECT estado, geracao FROM reserva WHERE id = ?`, *existente.ReservaID).Scan(&estado, &geracao)
		if semLinha(err) {
			encerrada = true
		} else if err != nil {
			return err
		} else if estado != ReservaAtiva || (existente.Geracao != nil && geracao != *existente.Geracao) {
			encerrada = true
		}
	} else {
		if err := q.QueryRowContext(ctx, `
			SELECT EXISTS(
				SELECT 1
				FROM despacho_controle dc
				JOIN reserva r ON r.id = dc.reserva_id
				WHERE dc.projeto = ? AND dc.ref = ? AND dc.ciclo = ? AND dc.papel = 'revisao'
				  AND dc.rodada = ? AND r.estado <> ?
			)`, existente.Projeto, existente.Ref, existente.Ciclo, existente.Rodada, ReservaAtiva).Scan(&encerrada); err != nil {
			return err
		}
	}
	if encerrada {
		return erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("rodada %d de %s/%d (ciclo %d) já foi encerrada e não pode ser alterada sem correção histórica explícita", existente.Rodada, existente.Projeto, existente.Ref, existente.Ciclo),
			"repita exatamente os mesmos campos para idempotência ou use --corrigir-historico para correção histórica explícita",
		)
	}
	return nil
}

// persistirDivergenciaControleTx grava divergencia = TRUE em despacho_controle e o evento no diário.
func (s *Store) persistirDivergenciaControleTx(ctx context.Context, tx *tx, coord *Coordenador, dc ControleDespacho, geracao int64, motivoDiv string) error {
	agora := s.agora()
	if _, err := tx.ExecContext(ctx, `
		UPDATE despacho_controle
		SET divergencia = TRUE, motivo = ?, resolvido_em = NULL, atualizado_em = ?
		WHERE reserva_id = ?`, motivoDiv, agora, dc.ReservaID); err != nil {
		return err
	}
	autorNome := ""
	if coord != nil {
		autorNome = coord.Nome
	}
	return s.registrar(ctx, tx, evento{
		coordenador: autorNome,
		ondaID:      dc.OndaID,
		projeto:     dc.Projeto,
		ref:         dc.Ref,
		tipo:        "us.despacho_divergencia",
		detalhe: map[string]any{
			"reserva_id":       dc.ReservaID,
			"geracao":          geracao,
			"papel":            dc.Papel,
			"rodada":           dc.Rodada,
			"esperado_modelo":  dc.EsperadoModelo,
			"observado_modelo": derefStr(dc.ModeloObservado),
			"divergencia":      true,
			"motivo":           motivoDiv,
		},
	})
}

// verificarConferenciaReservaTx valida em RenovarReserva (com ou sem StatusUS) que a identidade
// (geração, pane, papel, rodada) corresponde à confirmação da reserva. Quando exigeConferido é true
// (transição com StatusUS), bloqueia se ainda não conferido. Se pane ou geração mudarem após
// conferência, invalida a confirmação persistindo divergencia = TRUE (commitada pelo chamador).
func (s *Store) verificarConferenciaReservaTx(
	ctx context.Context,
	tx *tx,
	coord *Coordenador,
	reservaID, geracao, ondaID int64,
	projeto string,
	ref, cicloAtual int,
	paneEfetivo string,
	papel *string,
	rodada *int,
	exigeConferido bool,
) (errNegocio error, persistiuDivergencia bool, errDB error) {
	if s.ultima < 24 {
		return nil, false, nil
	}
	dc, err := lerControleDespachoTx(ctx, tx, reservaID)
	if semLinha(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if dc.Ciclo != cicloAtual || dc.OndaID != ondaID {
		return erroContrato(
			"tentativa_encerrada",
			fmt.Sprintf("reserva %d pertence ao ciclo %d (onda %d), não ao ciclo atual %d (onda %d)", reservaID, dc.Ciclo, dc.OndaID, cicloAtual, ondaID),
			"libere a reserva do ciclo anterior e obtenha uma nova reserva no ciclo atual",
		), false, nil
	}
	if dc.Divergencia {
		if !exigeConferido && strings.TrimSpace(paneEfetivo) == "" {
			return nil, false, nil
		}
		msg := fmt.Sprintf("reserva %d bloqueada por divergência de identidade/modelo", reservaID)
		if dc.Motivo != nil && *dc.Motivo != "" {
			msg += ": " + *dc.Motivo
		}
		return erroContrato("divergencia_modelo", msg, "encerre o pane divergente e reconcilie a identidade antes de prosseguir"), false, nil
	}
	if !dc.Conferido {
		if !exigeConferido {
			return nil, false, nil
		}
		return erroContrato("conferencia_pendente", fmt.Sprintf("reserva %d possui contrato validado mas sem conferência do modelo real", reservaID), "rode `orq despacho conferir --reserva ...` ou informe --contrato e identidade no `reserva renovar`"), false, nil
	}

	// Valida PRIMEIRO o escopo (papel e rodada) contra o controle persistido ANTES de comparar pane
	// ou gravar divergência, tanto na renovação com StatusUS quanto sem StatusUS (B2 R11).
	if papel != nil && strings.TrimSpace(*papel) != "" && strings.TrimSpace(*papel) != dc.Papel {
		return erroContrato("contrato_divergente", fmt.Sprintf("papel %q diverge do papel %q conferido na reserva %d", *papel, dc.Papel, reservaID), "use o papel do contrato conferido"), false, nil
	}
	if rodada != nil && *rodada > 0 && *rodada != dc.Rodada {
		return erroContrato("contrato_divergente", fmt.Sprintf("rodada %d diverge da rodada %d conferida na reserva %d", *rodada, dc.Rodada, reservaID), "use a rodada do contrato conferido"), false, nil
	}

	var motivoDiv string
	paneConf := ""
	if dc.PaneObservado != nil {
		paneConf = strings.TrimSpace(*dc.PaneObservado)
	}
	switch {
	case dc.Geracao != geracao:
		motivoDiv = fmt.Sprintf("geração %d diverge da geração %d conferida na reserva %d", geracao, dc.Geracao, reservaID)
	case strings.TrimSpace(paneEfetivo) != "" && (paneConf == "" || strings.TrimSpace(paneEfetivo) != paneConf):
		motivoDiv = fmt.Sprintf("pane executado %q diverge do pane conferido %q na reserva %d", strings.TrimSpace(paneEfetivo), paneConf, reservaID)
	case exigeConferido && (paneConf == "" || strings.TrimSpace(paneEfetivo) != paneConf):
		motivoDiv = fmt.Sprintf("pane executado %q diverge do pane conferido %q na reserva %d", strings.TrimSpace(paneEfetivo), paneConf, reservaID)
	}
	if motivoDiv != "" {
		if err := s.persistirDivergenciaControleTx(ctx, tx, coord, dc, geracao, motivoDiv); err != nil {
			return nil, false, err
		}
		return erroContrato("divergencia_modelo", motivoDiv, "encerre o pane divergente e registre nova conferência positiva antes de prosseguir"), true, nil
	}
	return nil, false, nil
}

// tipoOperacaoStatus classifica cada chamada de AtualizarStatus dentro da transação antes de
// qualquer comparação de identidade, escrita de divergência ou mutação da US/reserva.
type tipoOperacaoStatus string

const (
	opStatusLegado           tipoOperacaoStatus = "legado"
	opStatusAdministrativa   tipoOperacaoStatus = "administrativa"
	opStatusEntregaCombinada tipoOperacaoStatus = "entrega_combinada"
	opStatusComTentativa     tipoOperacaoStatus = "status_com_tentativa"
)

// classificarEResolverTentativaStatusTx implementa a alternativa 1 do desenho A:
// na mesma transação e ANTES de qualquer efeito (inclusive persistência de divergência,
// herança ou atualização da US/reserva), classifica a operação e resolve a tentativa produtora.
//
// Regras:
//   - Entrega combinada controlada (`temRevisao` com controle 2E ou IDs): valida primeiro IDs
//     divergentes (`tentativa_encerrada`), depois exige o par completo `--reserva` + `--geracao`
//     (`tentativa_obrigatoria`), sem gravar divergência nem alterar estado. Repetição idempotente
//     pós-liberação do `done` combinado identificado é reconhecida sem escrita.
//   - Status com tentativa explícita (inclusive `wait` com `--reserva`/`--geracao`): recusa
//     identificação obsoleta (`tentativa_encerrada`) ou incompleta (`tentativa_obrigatoria`) sem escrita.
//   - Legado sem controle 2E e sem IDs: liberado integralmente.
//   - Administração explícita sem IDs e sem revisão combinada: `wait` de recuperação é livre;
//     demais status preservam a conferência contra a tentativa vigente/última conferida do ciclo.
type efeitoStatus string

const (
	efeitoStatusNormal efeitoStatus = "normal"
	efeitoStatusNoOp   efeitoStatus = "noop"
)

func (s *Store) classificarEResolverTentativaStatusTx(
	ctx context.Context,
	tx *tx,
	coord *Coordenador,
	alvo usAlvo,
	atual US,
	m MudancaStatus,
	temRevisao bool,
	rodadaRev int,
	efPane, efPapel *string,
	efRodada *int,
	modeloSolicitado, esforcoSolicitado *string,
) (resResolvidaID int64, op tipoOperacaoStatus, efeito efeitoStatus, modResolvido, esfResolvido *string, errNegocio error, persistiuDivergencia bool, errDB error) {
	if s.ultima < 24 {
		return 0, opStatusLegado, efeitoStatusNormal, nil, nil, nil, false, nil
	}

	var temControleUS bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM despacho_controle
			WHERE projeto = ? AND ref = ?
		)`, alvo.Projeto, alvo.Ref).Scan(&temControleUS); err != nil {
		return 0, opStatusLegado, efeitoStatusNormal, nil, nil, nil, false, err
	}

	temAlgumID := m.ReservaID != nil || m.Geracao != nil
	switch {
	case temRevisao && (temControleUS || temAlgumID):
		op = opStatusEntregaCombinada
	case temAlgumID:
		op = opStatusComTentativa
	case !temControleUS:
		op = opStatusLegado
	default:
		op = opStatusAdministrativa
	}

	if op == opStatusLegado {
		return 0, op, efeitoStatusNormal, nil, nil, nil, false, nil
	}

	// Carrega reserva ativa da US com onda e validade (priorizando classe de revisão em entrega combinada
	// e controle conferido do ciclo/onda atuais nos demais casos).
	var (
		ativoID    int64
		ativoGen   int64
		ativoOnda  int64
		ativoVenc  string
		temAtiva   bool
		confID     int64
		confGen    int64
		temConfAtv bool
	)
	if op == opStatusEntregaCombinada {
		errAt := tx.QueryRowContext(ctx, `
			SELECT id, geracao, onda_id, vence_em
			FROM reserva
			WHERE projeto = ? AND ref = ? AND classe = ? AND estado = ?
			ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, ClasseRevisor, ReservaAtiva).Scan(&ativoID, &ativoGen, &ativoOnda, &ativoVenc)
		if errAt == nil {
			temAtiva = true
		} else if !semLinha(errAt) {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, errAt
		}
	}
	// A consulta identifica a última tentativa confirmada do ciclo/onda com reserva ativa, com ou sem
	// pane observado: o pane só decide se a evidência preenche campos omitidos, nunca se ela limita o
	// que a entrega declara (B1 R14).
	errConf := tx.QueryRowContext(ctx, `
		SELECT dc.reserva_id, r.geracao, r.onda_id, r.vence_em
		FROM despacho_controle dc
		JOIN reserva r ON r.id = dc.reserva_id
		WHERE dc.projeto = ? AND dc.ref = ? AND dc.ciclo = ? AND dc.onda_id = ?
		  AND r.estado = ? AND dc.conferido = TRUE AND dc.divergencia = FALSE
		ORDER BY dc.id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, atual.Ciclo, alvo.ondaID, ReservaAtiva).Scan(&confID, &confGen, &ativoOnda, &ativoVenc)
	if errConf == nil {
		temConfAtv = true
		if !temAtiva {
			ativoID, ativoGen, temAtiva = confID, confGen, true
		}
	} else if !semLinha(errConf) {
		return 0, op, efeitoStatusNormal, nil, nil, nil, false, errConf
	}
	if !temAtiva {
		errAny := tx.QueryRowContext(ctx, `
			SELECT id, geracao, onda_id, vence_em
			FROM reserva
			WHERE projeto = ? AND ref = ? AND estado = ?
			ORDER BY id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, ReservaAtiva).Scan(&ativoID, &ativoGen, &ativoOnda, &ativoVenc)
		if errAny == nil {
			temAtiva = true
		} else if !semLinha(errAny) {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, errAny
		}
	}

	agoraStr := s.Now().UTC().Format(time.RFC3339)

	// 1. Entregas combinadas controladas e status com tentativa explícita:
	// valida tentativa produtora, validade, ciclo e onda ANTES de qualquer comparação de identidade ou divergência!
	if op == opStatusEntregaCombinada || op == opStatusComTentativa {
		// Caso especial de repetição idempotente integral do `done` combinado identificado após liberação da reserva.
		if op == opStatusEntregaCombinada && !temAtiva && atual.Status == "done" && m.Status == "done" &&
			m.ReservaID != nil && m.Geracao != nil && rodadaRev >= 1 {
			existente, achou, errLer := s.lerRevisaoRodada(ctx, tx, alvo.Projeto, alvo.Ref, atual.Ciclo, rodadaRev)
			if errLer != nil {
				return 0, op, efeitoStatusNormal, nil, nil, nil, false, errLer
			}
			if achou && existente.ReservaID != nil && *existente.ReservaID == *m.ReservaID &&
				existente.Geracao != nil && *existente.Geracao == *m.Geracao &&
				existente.Resultado == "aprovada" && iguais(existente.SHA, m.SHA) &&
				achadosIguais(existente.Achados, m.Achados) && iguais(existente.CausaRetorno, m.CausaRetorno) {
				igual := true
				if m.Papel != nil && (atual.Papel == nil || strings.TrimSpace(*m.Papel) != strings.TrimSpace(*atual.Papel)) {
					igual = false
				}
				if m.Modelo != nil && (existente.Modelo == nil || !strings.EqualFold(strings.TrimSpace(*m.Modelo), strings.TrimSpace(*existente.Modelo))) {
					igual = false
				}
				if m.Esforco != nil && (existente.Esforco == nil || !strings.EqualFold(strings.TrimSpace(*m.Esforco), strings.TrimSpace(*existente.Esforco))) {
					igual = false
				}
				if igual && m.Pane != nil && strings.TrimSpace(*m.Pane) != "" {
					var paneProd sql.NullString
					errPn := tx.QueryRowContext(ctx, `
						SELECT COALESCE(NULLIF(dc.pane_observado, ''), r.pane_id)
						FROM reserva r
						LEFT JOIN despacho_controle dc ON dc.reserva_id = r.id
						WHERE r.id = ?`, *existente.ReservaID).Scan(&paneProd)
					if errPn == nil && paneProd.Valid && strings.TrimSpace(paneProd.String) != "" &&
						strings.TrimSpace(*m.Pane) != strings.TrimSpace(paneProd.String) {
						igual = false
					}
				}
				if igual {
					// Repetição integral pós-liberação: encerra sem escrita alguma (efeitoStatusNoOp)!
					return 0, op, efeitoStatusNoOp, nil, nil, nil, false, nil
				}
			}
		}

		if !temAtiva {
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"tentativa_encerrada",
				fmt.Sprintf("não há reserva ativa para %s/%d correspondente à tentativa informada", alvo.Projeto, alvo.Ref),
				"descarte a entrega da tentativa encerrada ou obtenha nova reserva",
			), false, nil
		}
		if m.ReservaID != nil && *m.ReservaID != ativoID {
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"tentativa_encerrada",
				fmt.Sprintf("entrega da reserva %d não corresponde à reserva ativa %d", *m.ReservaID, ativoID),
				"descarte a entrega da tentativa anterior e aguarde a tentativa vigente",
			), false, nil
		}
		if m.Geracao != nil && *m.Geracao != ativoGen {
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"tentativa_encerrada",
				fmt.Sprintf("entrega da geração %d não corresponde à geração ativa %d da reserva %d", *m.Geracao, ativoGen, ativoID),
				"descarte a entrega da geração anterior e aguarde a tentativa vigente",
			), false, nil
		}
		if m.ReservaID == nil || m.Geracao == nil {
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"tentativa_obrigatoria",
				fmt.Sprintf("operação controlada em %s/%d exige identificar o par completo da tentativa produtora (--reserva e --geracao)", alvo.Projeto, alvo.Ref),
				fmt.Sprintf("informe --reserva %d --geracao %d (e --pane se aplicável), ou use `orq us revisao` + `orq us status done`", ativoID, ativoGen),
			), false, nil
		}
		if ativoVenc <= agoraStr {
			return 0, op, efeitoStatusNormal, nil, nil, conflito(
				CodigoReservaExpirada,
				fmt.Sprintf("reserva %d venceu em %s e não pode autorizar entrega", ativoID, ativoVenc),
				"reconcilie o pane e obtenha uma nova reserva antes de entregar",
			), false, nil
		}
		if ativoOnda != alvo.ondaID {
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"tentativa_encerrada",
				fmt.Sprintf("reserva ativa %d pertence à onda %d, não à onda atual %d", ativoID, ativoOnda, alvo.ondaID),
				"obtenha uma reserva na onda atual da US",
			), false, nil
		}
		// Confere se a reserva ativa possui controle de OUTRO ciclo/onda (ex.: reabertura C1 -> C2).
		dcAt, errDC := lerControleDespachoTx(ctx, tx, ativoID)
		temDCAt := errDC == nil
		if temDCAt {
			if dcAt.Ciclo != atual.Ciclo || dcAt.OndaID != alvo.ondaID {
				return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
					"tentativa_encerrada",
					fmt.Sprintf("reserva %d pertence ao ciclo %d (onda %d), não ao ciclo atual %d (onda %d)", ativoID, dcAt.Ciclo, dcAt.OndaID, atual.Ciclo, alvo.ondaID),
					"obtenha e confira uma nova reserva para o ciclo atual",
				), false, nil
			}
		} else if !semLinha(errDC) {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, errDC
		}

		// Tentativa produtora válida, vigente e autorizada no ciclo/onda atuais!
		if m.Status == "wait" {
			if m.Pane != nil || m.Papel != nil || m.Rodada != nil || m.Modelo != nil || m.Esforco != nil {
				return 0, op, efeitoStatusNormal, nil, nil, uso(
					"transição para wait sob controle de despacho não pode alterar pane, papel, rodada, modelo ou esforço conferidos da tentativa",
					"use `orq us status <ref> wait` sem flags de identidade para preservar o pane conferido",
				), false, nil
			}
			return ativoID, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
			return ativoID, op, efeitoStatusNormal, nil, nil, err, false, nil
		}
		// A identidade é conferida contra a conferência da PRÓPRIA tentativa identificada, com ou sem
		// pane; conferência pendente ou divergente já foi recusada acima.
		if !temDCAt {
			return ativoID, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		// A rodada efetiva da entrega identificada precisa ser a da própria tentativa. Um pedido cuja
		// rodada (informada ou, se omitida, a atual da US) é outra não pode ser atribuído a ela: é
		// recusado fora de escopo ANTES de qualquer comparação de identidade ou divergência gravada (R16).
		if efRodada != nil && *efRodada > 0 && *efRodada != dcAt.Rodada {
			origem := "informada"
			if m.Rodada == nil {
				origem = "atual da US, pois --rodada foi omitida"
			}
			return 0, op, efeitoStatusNormal, nil, nil, erroContrato(
				"contrato_divergente",
				fmt.Sprintf("a tentativa (reserva %d, geração %d) é da rodada %d, mas o pedido vale para a rodada %d (%s)", ativoID, ativoGen, dcAt.Rodada, *efRodada, origem),
				fmt.Sprintf("repita com --rodada %d para entregar na rodada da tentativa", dcAt.Rodada),
			), false, nil
		}
		confirmadaAt, _ := evidenciaDaTentativa(dcAt, ativoGen)
		if !confirmadaAt && dcAt.Geracao == ativoGen {
			return ativoID, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		// Papel e rodada chegam já resolvidos uma única vez (resolverAutoriaStatusTx): o declarado, a
		// tentativa identificada e, só por último, o guardado na US. Campos omitidos de modelo/esforço
		// herdam da tentativa atual (dc) apenas com pane conferido (B1 R11, R15).
		modRes, esfRes, errNeg, pers, errTx := s.validarIdentidadeContraControleStatusTx(ctx, tx, coord, ativoID, ativoGen, true, m.Status, temRevisao, m.SHA, efPane, efPapel, efRodada, modeloSolicitado, esforcoSolicitado)
		return ativoID, op, efeitoStatusNormal, modRes, esfRes, errNeg, pers, errTx
	}

	// 2. Operação administrativa explícita (sem IDs de tentativa e sem revisão combinada):
	// `wait` de recuperação sob controle 2E é permitido APENAS sem alterar identidade da tentativa!
	if m.Status == "wait" {
		if m.Pane != nil || m.Papel != nil || m.Rodada != nil || m.Modelo != nil || m.Esforco != nil {
			return 0, op, efeitoStatusNormal, nil, nil, uso(
				"recuperação administrativa para wait sob controle de despacho não pode alterar pane, papel, rodada, modelo ou esforço da tentativa",
				"use apenas `orq us status <ref> wait` sem flags de identidade",
			), false, nil
		}
		return 0, op, efeitoStatusNormal, nil, nil, nil, false, nil
	}
	if err := s.verificarBloqueioDivergenciaUS(ctx, tx, alvo.Projeto, alvo.Ref); err != nil {
		return 0, op, efeitoStatusNormal, nil, nil, err, false, nil
	}
	resID, resGen, ativa := confID, confGen, temConfAtv
	if !ativa {
		if m.Status != "done" {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		errUlt := tx.QueryRowContext(ctx, `
			SELECT dc.reserva_id, dc.geracao
			FROM despacho_controle dc
			WHERE dc.projeto = ? AND dc.ref = ? AND dc.ciclo = ? AND dc.onda_id = ?
			  AND dc.conferido = TRUE AND dc.divergencia = FALSE
			ORDER BY dc.id DESC LIMIT 1`, alvo.Projeto, alvo.Ref, atual.Ciclo, alvo.ondaID).Scan(&resID, &resGen)
		if semLinha(errUlt) {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		if errUlt != nil {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, errUlt
		}
	}
	dcAdm, errAdm := lerControleDespachoTx(ctx, tx, resID)
	if errAdm != nil {
		return 0, op, efeitoStatusNormal, nil, nil, nil, false, errAdm
	}
	papelEsc, rodadaEsc := efPapel, efRodada
	if _, comPane := evidenciaDaTentativa(dcAdm, dcAdm.Geracao); !comPane {
		// Conferência sem pane na intervenção administrativa: só o modelo/esforço declarado para o
		// mesmo papel da tentativa conferida é confrontado; papel e rodada herdados da US e modelo
		// de outro papel (ex.: executor) não são evidência contra ela (R15).
		if (modeloSolicitado == nil && esforcoSolicitado == nil) || papelDoModelo(m, atual) != dcAdm.Papel {
			return 0, op, efeitoStatusNormal, nil, nil, nil, false, nil
		}
		papelEsc, rodadaEsc = m.Papel, efRodada
	}
	modRes, esfRes, errNeg, pers, errTx := s.validarIdentidadeContraControleStatusTx(ctx, tx, coord, resID, resGen, ativa, m.Status, false, nil, efPane, papelEsc, rodadaEsc, modeloSolicitado, esforcoSolicitado)
	return resID, op, efeitoStatusNormal, modRes, esfRes, errNeg, pers, errTx
}

// autoriaStatus é o produtor e a rodada de uma mudança de status, resolvidos uma única vez no início
// da transação e usados por todos os passos seguintes — classificação, escopo, divergência,
// herança pela decisão, projeção na US, diário e rodada — para que nenhum deles escolha outra (R16).
type autoriaStatus struct {
	// tentativa é o controle da tentativa identificada pelo par completo (reserva, geração) desta
	// US; nulo sem par completo, sem controle ou com geração de outra tentativa.
	tentativa *ControleDespacho
	// rodada efetiva: a informada; senão a atual da US; senão (US sem rodada) a da tentativa.
	rodada            *int
	rodadaDaTentativa bool
	// papel efetivo do produtor: o informado; o revisor na entrega combinada; o da tentativa
	// identificada; só por último o guardado na US.
	papel *string
	// papelProdutor decide a qual par por papel pertence o modelo/esforço informado.
	papelProdutor string
}

// resolverAutoriaStatusTx resolve a autoria (tentativa e papel) e a rodada efetiva de uma mudança
// de status, sem escrever nada. A rodada omitida vale a atual da US, e não a da tentativa, para que
// um pedido ambíguo seja recusado fora de escopo em vez de reinterpretado; só quando a US ainda não
// tem rodada a da tentativa identificada é a única possível. `wait` nunca altera a tentativa.
func (s *Store) resolverAutoriaStatusTx(ctx context.Context, q querier, alvo usAlvo, atual US, m MudancaStatus, temRevisao bool) (autoriaStatus, error) {
	var a autoriaStatus
	if s.ultima >= 24 && m.ReservaID != nil && m.Geracao != nil {
		dc, err := lerControleDespachoTx(ctx, q, *m.ReservaID)
		switch {
		case err == nil:
			if dc.Projeto == alvo.Projeto && dc.Ref == alvo.Ref && dc.Geracao == *m.Geracao {
				a.tentativa = &dc
			}
		case !semLinha(err):
			return a, err
		}
	}
	identificada := a.tentativa != nil && m.Status != "wait"
	switch {
	case m.Rodada != nil:
		a.rodada = m.Rodada
	case atual.Rodada != nil:
		a.rodada = atual.Rodada
	case identificada:
		r := a.tentativa.Rodada
		a.rodada, a.rodadaDaTentativa = &r, true
	}
	switch {
	case m.Papel != nil:
		a.papel = m.Papel
	case temRevisao:
		p := "revisao"
		a.papel = &p
	case identificada:
		p := a.tentativa.Papel
		a.papel = &p
	default:
		a.papel = atual.Papel
	}
	a.papelProdutor = papelDoModelo(m, atual)
	if m.Papel == nil && identificada && !temRevisao {
		// O modelo informado num status identificado pertence ao papel da tentativa que o declara,
		// não ao papel inferido do status destino.
		a.papelProdutor = a.tentativa.Papel
	}
	return a, nil
}

// conferirIdentidadeResolvidaTx confronta o par (modelo, esforço) já resolvido de uma entrega —
// inclusive o que veio da decisão gravada pelo mesmo produtor — com a conferência confirmada da
// tentativa, sem preencher nada. Uma decisão declarada antes da conferência não volta para a US,
// a rodada ou o diário se a conferência a contradiz; a recusa não grava divergência, porque não é
// observação nova da execução (R15).
func (s *Store) conferirIdentidadeResolvidaTx(ctx context.Context, q querier, reservaID int64, modelo, esforco *string) error {
	if s.ultima < 24 || reservaID <= 0 || (modelo == nil && esforco == nil) {
		return nil
	}
	dc, err := lerControleDespachoTx(ctx, q, reservaID)
	if semLinha(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if confirmada, _ := evidenciaDaTentativa(dc, dc.Geracao); !confirmada {
		return nil
	}
	_, _, _, err = validarIdentidadeEfetivaControle(dc, modelo, esforco, nil, "na identidade resolvida da entrega (inclui a decisão já gravada da rodada)", false)
	return err
}

// resolverIdentidadeTentativaTx resolve UMA única vez o par (modelo, esforço) de uma tentativa
// identificada (reserva, geração) usando a mesma regra em AtualizarStatus e RenovarReserva:
//  1. valores declarados na chamada (modDecl, esfDecl);
//  2. para revisão, campos omitidos herdados da decisão gravada no (ciclo, rodada) pelo MESMO
//     produtor (reserva, geração), sem nunca herdar de outro produtor;
//  3. campos ainda omitidos completados pela conferência positiva com pane (modConf, esfConf);
//  4. confrontação final do par resolvido inteiro contra a conferência confirmada (R17).
func (s *Store) resolverIdentidadeTentativaTx(
	ctx context.Context,
	q querier,
	projeto string,
	ref, ciclo int,
	papel string,
	rodada int,
	reservaID, geracao *int64,
	modDecl, esfDecl *string,
	modConf, esfConf *string,
	resConfID int64,
) (*string, *string, error) {
	mod, esf := modDecl, esfDecl
	if papel == "revisao" && rodada >= 1 {
		decisao, achou, err := s.lerRevisaoRodada(ctx, q, projeto, ref, ciclo, rodada)
		if err != nil {
			return nil, nil, err
		}
		mod, esf, _ = herdarIdentidadeDaDecisao(decisao, achou, reservaID, geracao, mod, esf, nil)
	}
	if mod == nil {
		mod = modConf
	}
	if esf == nil {
		esf = esfConf
	}
	if err := s.conferirIdentidadeResolvidaTx(ctx, q, resConfID, mod, esf); err != nil {
		return nil, nil, err
	}
	return mod, esf, nil
}

// validarIdentidadeContraControleStatusTx valida PRIMEIRO o escopo (papel, rodada e SHA) antes de
// comparar pane/modelo/esforço ou gravar divergência na tentativa resolvida (Bloqueante 3 R9).
func (s *Store) validarIdentidadeContraControleStatusTx(
	ctx context.Context,
	tx *tx,
	coord *Coordenador,
	resID, resGen int64,
	ativa bool,
	statusDestino string,
	temRevisao bool,
	shaEntrega *string,
	paneEfetivo, papelEfetivo *string,
	rodadaEfetiva *int,
	modeloEfetivo, esforcoEfetivo *string,
) (modResolvido, esfResolvido *string, errNegocio error, persistiuDivergencia bool, errDB error) {
	dc, err := lerControleDespachoTx(ctx, tx, resID)
	if err != nil {
		return nil, nil, nil, false, err
	}

	// 1. Escopo da entrega (papel, rodada, SHA) ANTES de qualquer persistência de divergência!
	if papelEfetivo != nil && strings.TrimSpace(*papelEfetivo) != "" && strings.TrimSpace(*papelEfetivo) != dc.Papel {
		return nil, nil, erroContrato("contrato_divergente", fmt.Sprintf("papel %q em us status (%s) diverge do papel conferido %q na reserva %d", *papelEfetivo, statusDestino, dc.Papel, resID), "use o papel do contrato conferido"), false, nil
	}
	if rodadaEfetiva != nil && *rodadaEfetiva > 0 && *rodadaEfetiva != dc.Rodada {
		return nil, nil, erroContrato("contrato_divergente", fmt.Sprintf("rodada %d em us status (%s) diverge da rodada conferida %d na reserva %d", *rodadaEfetiva, statusDestino, dc.Rodada, resID), "use a rodada do contrato conferido"), false, nil
	}
	if temRevisao && strings.TrimSpace(dc.SHA) != "" {
		shaStr := ""
		if shaEntrega != nil {
			shaStr = strings.TrimSpace(*shaEntrega)
		}
		if (statusDestino == "done" && shaStr == "") || (shaStr != "" && !strings.EqualFold(shaStr, strings.TrimSpace(dc.SHA))) {
			return nil, nil, erroContrato("contrato_divergente", fmt.Sprintf("SHA %q na entrega diverge do SHA %q conferido na reserva %d", shaStr, dc.SHA, resID), "entregue apenas o SHA conferido no contrato"), false, nil
		}
	}

	// 2. Identidade efetiva (geração, pane, modelo, família, esforço) da tentativa correspondente.
	var motivoDiv string
	paneConf := derefStr(dc.PaneObservado)
	switch {
	case ativa && dc.Geracao != resGen:
		motivoDiv = fmt.Sprintf("geração %d diverge da geração %d conferida na reserva %d", resGen, dc.Geracao, resID)
	case paneEfetivo != nil && strings.TrimSpace(*paneEfetivo) != "" && paneConf != "" && strings.TrimSpace(*paneEfetivo) != strings.TrimSpace(paneConf):
		motivoDiv = fmt.Sprintf("us status alterou pane para %q, divergente do pane conferido %q na reserva %d", strings.TrimSpace(*paneEfetivo), paneConf, resID)
	default:
		var errID error
		_, comPane := evidenciaDaTentativa(dc, dc.Geracao)
		modResolvido, esfResolvido, _, errID = validarIdentidadeEfetivaControle(dc, modeloEfetivo, esforcoEfetivo, nil, "em us status", comPane)
		if errID != nil {
			motivoDiv = errID.Error()
		}
	}
	if motivoDiv != "" {
		if ativa {
			if err := s.persistirDivergenciaControleTx(ctx, tx, coord, dc, resGen, motivoDiv); err != nil {
				return nil, nil, nil, false, err
			}
			return nil, nil, erroContrato("divergencia_modelo", motivoDiv, "encerre o pane divergente e registre nova conferência positiva antes de prosseguir"), true, nil
		}
		return nil, nil, erroContrato("divergencia_modelo", motivoDiv, "use a identidade conferida da tentativa ao concluir a US"), false, nil
	}
	return modResolvido, esfResolvido, nil, false, nil
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
