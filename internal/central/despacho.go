package central

import (
	"encoding/json"
	"fmt"
	"strings"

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
// Campos vazios/zero não restringem a validação.
type AlvoDespacho struct {
	Onda    string
	Projeto string
	US      string
	Papel   string
	Rodada  int
	SHA     string
	AteOnda string // plano, mr-pronta ou merge (quando conferido contra a onda)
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
	PaneID           string `json:"pane_id,omitempty"`
	EsperadoHarness  string `json:"esperado_harness"`
	EsperadoModelo   string `json:"esperado_modelo"`
	EsperadoFamilia  string `json:"esperado_familia"`
	ObservadoModelo  string `json:"observado_modelo"`
	ObservadoFamilia string `json:"observado_familia"`
	Motivo           string `json:"motivo,omitempty"`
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
// consistência do modelo/família, separação de famílias na revisão independente e aderência ao alvo.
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
	familia := strings.ToLower(strings.TrimSpace(c.Escolhido.Familia))
	if harness == "" || modelo == "" || familia == "" {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", "escolhido precisa informar harness, modelo e familia", "verifique a seleção do agente")
	}
	if err := validarModelo("escolhido.modelo", &modelo); err != nil {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_invalido", output.AsError(err).Cause, output.AsError(err).Recovery)
	}
	if famDerivada, ok := FamiliaDe(modelo); ok && famDerivada.Chave != familia {
		return ResultadoValidacaoContrato{}, erroContrato(
			"contrato_invalido",
			fmt.Sprintf("família %q diverge do modelo %q (esperada %q)", familia, modelo, famDerivada.Chave),
			"corrija o mapeamento modelo/família no contrato",
		)
	}

	// Revisão independente: impede mesma família do executor sem exceção humana explícita.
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
			if ef == familia {
				return ResultadoValidacaoContrato{}, erroContrato(
					"violacao_separacao_familias",
					fmt.Sprintf("revisor da família %q coincide com a família do executor (%s)", familia, strings.Join(execFams, ", ")),
					"selecione um revisor de família distinta ou registre exceção humana explícita",
				)
			}
		}
	}

	// Conferência contra o alvo do despacho (quando informado).
	if alvo.Onda != "" && strings.TrimSpace(c.Onda) != "" && strings.TrimSpace(c.Onda) != strings.TrimSpace(alvo.Onda) {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato da onda %q não corresponde à onda %q", c.Onda, alvo.Onda), "gere um novo contrato para a onda atual")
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
	if alvo.SHA != "" && strings.TrimSpace(c.SHA) != "" && !strings.EqualFold(strings.TrimSpace(c.SHA), strings.TrimSpace(alvo.SHA)) {
		return ResultadoValidacaoContrato{}, erroContrato("contrato_divergente", fmt.Sprintf("contrato do SHA %q não corresponde ao SHA %q", c.SHA, alvo.SHA), "atualize o contrato para o SHA atual antes de despachar")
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
		Onda:           c.Onda,
		Projeto:        c.Projeto,
		US:             c.US,
		Papel:          c.Papel,
		Rodada:         c.Rodada,
		Escopo:         c.EscopoAutorizacao.Escopo,
		Harness:        harness,
		Modelo:         modelo,
		Esforco:        strings.TrimSpace(c.Escolhido.Esforco),
		Familia:        familia,
		ExcecaoFamilia: c.EscopoAutorizacao.ExcecaoFamilia,
	}, nil
}

// ConferirModeloObservado valida se a identidade e o modelo real observados no agente lançado
// correspondem ao contrato aprovado antes do despacho. Em revisão sem exceção humana, também
// impede que o modelo real caia na mesma família do executor.
func ConferirModeloObservado(c ContratoDespacho, obs IdentidadeObservada) (ResultadoConferenciaModelo, error) {
	val, err := ValidarContratoDespacho(c, AlvoDespacho{})
	if err != nil {
		return ResultadoConferenciaModelo{}, err
	}
	modeloObs := strings.TrimSpace(obs.Modelo)
	if modeloObs == "" {
		return ResultadoConferenciaModelo{}, uso("modelo observado vazio", "informe o modelo real observado no agente")
	}
	famObs := strings.ToLower(strings.TrimSpace(obs.Familia))
	if famDerivada, ok := FamiliaDe(modeloObs); ok {
		if famObs != "" && famObs != famDerivada.Chave {
			res := ResultadoConferenciaModelo{
				Conferido:        true,
				Divergencia:      true,
				PaneID:           strings.TrimSpace(obs.PaneID),
				EsperadoHarness:  val.Harness,
				EsperadoModelo:   val.Modelo,
				EsperadoFamilia:  val.Familia,
				ObservadoModelo:  modeloObs,
				ObservadoFamilia: famObs,
				Motivo:           fmt.Sprintf("família observada %q diverge do modelo real %q (família %q)", famObs, modeloObs, famDerivada.Chave),
			}
			return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance novamente com o modelo contratado")
		}
		famObs = famDerivada.Chave
	}

	res := ResultadoConferenciaModelo{
		Conferido:        true,
		PaneID:           strings.TrimSpace(obs.PaneID),
		EsperadoHarness:  val.Harness,
		EsperadoModelo:   val.Modelo,
		EsperadoFamilia:  val.Familia,
		ObservadoModelo:  modeloObs,
		ObservadoFamilia: famObs,
	}

	if h := strings.TrimSpace(obs.Harness); h != "" && !strings.EqualFold(h, val.Harness) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("harness observado %q diverge do contratado %q", h, val.Harness)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance com o harness contratado")
	}
	if !strings.EqualFold(modeloObs, val.Modelo) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("modelo observado %q diverge do contratado %q", modeloObs, val.Modelo)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente ou gere um novo contrato antes de continuar")
	}
	if famObs != "" && !strings.EqualFold(famObs, val.Familia) {
		res.Divergencia = true
		res.Motivo = fmt.Sprintf("família observada %q diverge da contratada %q", famObs, val.Familia)
		return res, erroContrato("divergencia_modelo", res.Motivo, "encerre o pane divergente e lance com a família contratada")
	}
	if c.Papel == "revisao" && !c.EscopoAutorizacao.ExcecaoFamilia && famObs != "" {
		for _, ef := range familiasExecutorContrato(c) {
			if ef == famObs {
				res.Divergencia = true
				res.Motivo = fmt.Sprintf("modelo real %q (família %q) viola separação de famílias na revisão", modeloObs, famObs)
				return res, erroContrato("violacao_separacao_familias", res.Motivo, "encerre o pane e despache revisor de família distinta")
			}
		}
	}
	return res, nil
}
