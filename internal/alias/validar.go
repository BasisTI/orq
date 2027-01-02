package alias

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
)

// OpcoesValidar representa todos os parâmetros de `orq alias validar`.
type OpcoesValidar struct {
	ContratoPath      string
	ConfigPath        string
	LocalConfigPath   string
	Politica          *string
	SHA               *string
	Base              *string
	ModeloEfetivoPane *string
}

var chavesProibidasContrato = map[string]bool{
	"prompt":             true,
	"prompts":            true,
	"credenciais":        true,
	"credencial":         true,
	"token":              true,
	"tokens":             true,
	"secret":             true,
	"secrets":            true,
	"senha":              true,
	"password":           true,
	"settings":           true,
	"settings_json":      true,
	"permissoes_arquivo": true,
	"permissions":        true,
	"glab_config_dir":    true,
}

var camposObrigatoriosContrato = []string{
	"versao_contrato",
	"politica",
	"hash_politica",
	"status",
	"acao",
	"onda",
	"projeto",
	"us",
	"papel",
	"rodada",
	"base",
	"sha",
	"escopo_autorizacao",
	"executor_familia",
	"executor_familias",
	"escolhido",
	"observado",
	"descartes",
	"proximo_reavaliar_em",
	"propagar_para_outras_us",
	"bloqueia_apenas_despacho_afetado",
}

func contemChavesProibidas(obj any, caminho string) []string {
	var encontradas []string
	switch v := obj.(type) {
	case map[string]any:
		for k, val := range v {
			chaveNorm := strings.ToLower(strings.TrimSpace(k))
			rota := k
			if caminho != "" {
				rota = caminho + "." + k
			}
			if chavesProibidasContrato[chaveNorm] {
				encontradas = append(encontradas, rota)
			}
			encontradas = append(encontradas, contemChavesProibidas(val, rota)...)
		}
	case []any:
		for idx, item := range v {
			encontradas = append(encontradas, contemChavesProibidas(item, fmt.Sprintf("%s[%d]", caminho, idx))...)
		}
	}
	return encontradas
}

func inteiroJSON(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		s := n.String()
		if strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		val, err := strconv.ParseInt(s, 10, 64)
		return val, err == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	default:
		return 0, false
	}
}

// ValidarContrato valida um arquivo de contrato JSON existente, opcionalmente conferindo
// SHA, base, política/autonomia do TOML e modelo efetivo no pane.
func ValidarContrato(opts OpcoesValidar) (map[string]any, int) {
	if opts.LocalConfigPath != "" && opts.ConfigPath == "" {
		return map[string]any{"status": "erro_uso", "erro": "--local-config exige --config"}, ExitUsoOuConfig
	}

	var config map[string]any
	if opts.ConfigPath != "" {
		var err error
		config, err = CarregarConfig(opts.ConfigPath, opts.LocalConfigPath)
		if err != nil {
			return map[string]any{"status": "erro_config", "erro": err.Error()}, ExitUsoOuConfig
		}
	}

	bruto, err := os.ReadFile(opts.ContratoPath)
	if err != nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "leitura_ou_json_invalido", "erro": err.Error()}, ExitUsoOuConfig
	}

	dec := json.NewDecoder(bytes.NewReader(bruto))
	dec.UseNumber()
	var raiz any
	if err := dec.Decode(&raiz); err != nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "leitura_ou_json_invalido", "erro": err.Error()}, ExitUsoOuConfig
	}

	contrato, ok := raiz.(map[string]any)
	if !ok || contrato == nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "raiz_nao_objeto"}, ExitUsoOuConfig
	}

	if proibidas := contemChavesProibidas(contrato, ""); len(proibidas) > 0 {
		return map[string]any{
			"status":           "contrato_invalido",
			"motivo":           "campo_proibido_no_contrato",
			"campos_proibidos": proibidas,
		}, ExitUsoOuConfig
	}

	var ausentes []string
	for _, c := range camposObrigatoriosContrato {
		if _, exists := contrato[c]; !exists {
			ausentes = append(ausentes, c)
		}
	}
	if len(ausentes) > 0 {
		return map[string]any{
			"status":          "contrato_invalido",
			"motivo":          "campo_ausente",
			"campos_ausentes": ausentes,
		}, ExitUsoOuConfig
	}

	if v, _ := contrato["versao_contrato"].(string); v != VersaoContrato {
		return map[string]any{
			"status":           "contrato_invalido",
			"motivo":           "versao_contrato_incompativel",
			"versao_recebida":  contrato["versao_contrato"],
			"versao_suportada": VersaoContrato,
		}, ExitUsoOuConfig
	}

	polContrato, _ := contrato["politica"].(string)
	if !politicasConhecidas[polContrato] {
		return map[string]any{
			"status":   "contrato_invalido",
			"motivo":   "politica_desconhecida",
			"politica": contrato["politica"],
		}, ExitUsoOuConfig
	}

	hashPol, ok := contrato["hash_politica"].(string)
	if !ok || !reHashPol.MatchString(hashPol) {
		return map[string]any{"status": "contrato_invalido", "motivo": "hash_politica_invalido"}, ExitUsoOuConfig
	}

	escolhido, ok := contrato["escolhido"].(map[string]any)
	if !ok || escolhido == nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "escolhido_ausente_ou_invalido"}, ExitUsoOuConfig
	}
	for _, campoEsc := range []string{"alias", "harness", "modelo", "familia", "esforco"} {
		if _, exists := escolhido[campoEsc]; !exists {
			return map[string]any{
				"status":          "contrato_invalido",
				"motivo":          "campo_ausente",
				"campos_ausentes": []string{"escolhido." + campoEsc},
			}, ExitUsoOuConfig
		}
	}

	observado, ok := contrato["observado"].(map[string]any)
	if !ok || observado == nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "observado_invalido"}, ExitUsoOuConfig
	}
	for _, campoObs := range []string{"conferido", "modelo", "familia", "divergencia", "motivo"} {
		if _, exists := observado[campoObs]; !exists {
			return map[string]any{
				"status":          "contrato_invalido",
				"motivo":          "campo_ausente",
				"campos_ausentes": []string{"observado." + campoObs},
			}, ExitUsoOuConfig
		}
	}

	statusContrato, _ := contrato["status"].(string)
	obsDivergencia, _ := observado["divergencia"].(bool)
	if statusContrato != "selecionado" {
		if statusContrato == "pane_divergente" || obsDivergencia {
			return map[string]any{
				"status":                           "pane_divergente",
				"acao":                             "barrar_envio",
				"escolhido":                        escolhido,
				"observado":                        observado,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitPaneDivergente
		}
		return map[string]any{
			"status":          "contrato_invalido",
			"motivo":          "status_nao_executavel",
			"status_contrato": contrato["status"],
		}, ExitUsoOuConfig
	}

	if obsDivergencia {
		return map[string]any{
			"status":                           "pane_divergente",
			"acao":                             "barrar_envio",
			"escolhido":                        escolhido,
			"observado":                        observado,
			"bloqueia_apenas_despacho_afetado": true,
			"propagar_para_outras_us":          false,
		}, ExitPaneDivergente
	}

	modeloEscolhido := strings.TrimSpace(strCampo(escolhido, "modelo"))
	famEscolhido := strCampo(escolhido, "familia")
	famEscolhidoNorm := normalizarFamiliaAlias(famEscolhido)
	famEscolhidoMod := InferirFamiliaDoModelo(modeloEscolhido)
	if famEscolhidoMod == "" || famEscolhidoMod != famEscolhidoNorm {
		return map[string]any{
			"status": "contrato_invalido",
			"motivo": "escolhido_modelo_ou_familia_invalido",
		}, ExitUsoOuConfig
	}

	if obsConferido, _ := observado["conferido"].(bool); obsConferido {
		obsMod := strings.TrimSpace(strCampo(observado, "modelo"))
		obsFam := strCampo(observado, "familia")
		if !strings.EqualFold(obsMod, modeloEscolhido) || normalizarFamiliaAlias(obsFam) != famEscolhidoNorm {
			return map[string]any{
				"status":                           "pane_divergente",
				"acao":                             "barrar_envio",
				"escolhido":                        escolhido,
				"observado":                        observado,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitPaneDivergente
		}
	}

	var camposIDInvalidos []string
	for _, campoStr := range []string{"onda", "projeto", "us", "base"} {
		val, isStr := contrato[campoStr].(string)
		if !isStr || strings.TrimSpace(val) == "" {
			camposIDInvalidos = append(camposIDInvalidos, campoStr)
		}
	}
	rodadaVal, rodadaOK := inteiroJSON(contrato["rodada"])
	if !rodadaOK || rodadaVal < 1 {
		camposIDInvalidos = append(camposIDInvalidos, "rodada")
	}
	if len(camposIDInvalidos) > 0 {
		return map[string]any{
			"status":           "contrato_invalido",
			"motivo":           "identificacao_despacho_invalida",
			"campos_invalidos": camposIDInvalidos,
		}, ExitUsoOuConfig
	}

	if _, ok := asSlice(contrato["descartes"]); !ok {
		return map[string]any{"status": "contrato_invalido", "motivo": "descartes_invalido"}, ExitUsoOuConfig
	}

	escopoAut, ok := contrato["escopo_autorizacao"].(map[string]any)
	if !ok || escopoAut == nil {
		return map[string]any{"status": "contrato_invalido", "motivo": "escopo_autorizacao_invalido"}, ExitUsoOuConfig
	}

	if aliasesAutRaw, exists := escopoAut["aliases_autorizados"]; exists && aliasesAutRaw != nil {
		sliceAut, okSlice := asSlice(aliasesAutRaw)
		if !okSlice {
			return map[string]any{
				"status":  "contrato_invalido",
				"motivo":  "escopo_autorizacao_incompativel",
				"detalhe": "aliases_autorizados inválido",
			}, ExitUsoOuConfig
		}
		aliasEsc := strCampo(escolhido, "alias")
		encontrou := false
		for _, item := range sliceAut {
			s, isStr := item.(string)
			if !isStr {
				return map[string]any{
					"status":  "contrato_invalido",
					"motivo":  "escopo_autorizacao_incompativel",
					"detalhe": "aliases_autorizados inválido",
				}, ExitUsoOuConfig
			}
			if s == aliasEsc {
				encontrou = true
			}
		}
		if !encontrou {
			return map[string]any{
				"status":  "contrato_invalido",
				"motivo":  "escopo_autorizacao_incompativel",
				"detalhe": "escolhido fora de aliases_autorizados",
			}, ExitUsoOuConfig
		}
	}

	execFamRaw, ok := asSlice(contrato["executor_familias"])
	if !ok {
		return map[string]any{"status": "contrato_invalido", "motivo": "executor_familias_invalido"}, ExitUsoOuConfig
	}
	executorFamilias := make([]string, 0, len(execFamRaw)+1)
	addExecFam := func(s string) {
		norm := normalizarFamiliaAlias(s)
		if norm != "" && !containsStr(executorFamilias, norm) {
			executorFamilias = append(executorFamilias, norm)
		}
	}
	if rawExecFam, exists := contrato["executor_familia"]; exists && rawExecFam != nil {
		if s, isStr := rawExecFam.(string); isStr {
			addExecFam(s)
		}
	}
	for _, item := range execFamRaw {
		if s, isStr := item.(string); isStr {
			addExecFam(s)
		}
	}

	excecao, _ := escopoAut["excecao_familia"].(bool)
	papelContrato, _ := contrato["papel"].(string)
	if papelContrato == "revisao" && !excecao {
		if len(executorFamilias) == 0 {
			return map[string]any{"status": "contrato_invalido", "motivo": "executor_nao_informado"}, ExitUsoOuConfig
		}
		if containsStr(executorFamilias, famEscolhidoNorm) {
			return map[string]any{"status": "contrato_invalido", "motivo": "mesma_familia_executor"}, ExitParInvalido
		}
	}

	var shaContrato *string
	if rawSHA := contrato["sha"]; rawSHA != nil {
		s, isStr := rawSHA.(string)
		if !isStr || !reSHA.MatchString(s) {
			return map[string]any{"status": "contrato_invalido", "motivo": "sha_invalido"}, ExitUsoOuConfig
		}
		shaContrato = &s
	}

	if opts.SHA != nil {
		if !reSHA.MatchString(*opts.SHA) {
			return map[string]any{"status": "erro_uso", "erro": fmt.Sprintf("--sha inválido: %s", *opts.SHA)}, ExitUsoOuConfig
		}
		if shaContrato == nil || !strings.EqualFold(*shaContrato, *opts.SHA) {
			return map[string]any{
				"status":                           "sha_alterado",
				"acao":                             "revalidar_despacho",
				"sha_contrato":                     ptrStrOuNil(shaContrato),
				"sha_atual":                        *opts.SHA,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitDespachoStale
		}
	}

	baseContrato := strings.TrimSpace(strCampo(contrato, "base"))
	if opts.Base != nil {
		baseCLILimpa := strings.TrimSpace(*opts.Base)
		if baseCLILimpa == "" {
			return map[string]any{"status": "erro_uso", "erro": "--base vazio"}, ExitUsoOuConfig
		}
		if baseContrato != baseCLILimpa {
			return map[string]any{
				"status":                           "base_alterada",
				"acao":                             "revalidar_despacho",
				"base_contrato":                    baseContrato,
				"base_atual":                       baseCLILimpa,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitDespachoStale
		}
	}

	projetoContrato := strCampo(contrato, "projeto")
	if config != nil {
		politicaAtual, erroPol := ResolverPolitica(config, opts.Politica)
		if erroPol != "" || politicaAtual == "" {
			return map[string]any{"status": "erro_config", "motivo": erroPol}, ExitUsoOuConfig
		}
		hashAtual, err := CalcularHashPolitica(config, politicaAtual, projetoContrato)
		if err != nil {
			return map[string]any{"status": "erro_config", "erro": err.Error()}, ExitUsoOuConfig
		}
		if hashAtual != hashPol {
			return map[string]any{
				"status":                           "politica_alterada",
				"acao":                             "revalidar_despacho",
				"hash_politica_contrato":           hashPol,
				"hash_politica_atual":              hashAtual,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitDespachoStale
		}

		if opts.Base == nil {
			if projetos, ok := config["projetos"].(map[string]any); ok {
				if projCfg, ok2 := projetos[projetoContrato].(map[string]any); ok2 {
					if bb, ok3 := projCfg["branch_base"].(string); ok3 {
						if baseCfg := strings.TrimSpace(bb); baseCfg != "" && baseCfg != baseContrato {
							return map[string]any{
								"status":                           "base_alterada",
								"acao":                             "revalidar_despacho",
								"base_contrato":                    baseContrato,
								"base_atual":                       baseCfg,
								"bloqueia_apenas_despacho_afetado": true,
								"propagar_para_outras_us":          false,
							}, ExitDespachoStale
						}
					}
				}
			}
		}

		autEsperada := extrairAutonomiaEfetiva(config, projetoContrato)
		var modoEsperado any
		if v, ok := autEsperada["modo_autonomo"]; ok {
			modoEsperado = v
		}
		esperadoAut := map[string]any{
			"modo_autonomo":          modoEsperado,
			"acoes_automaticas":      asStringSlice(autEsperada["acoes_automaticas"]),
			"merge_automatico":       asStringSlice(autEsperada["merge_automatico"]),
			"transicoes_automaticas": asStringSlice(autEsperada["transicoes_automaticas"]),
		}
		var divergenciasAut []string
		for _, k := range []string{"modo_autonomo", "acoes_automaticas", "merge_automatico", "transicoes_automaticas"} {
			if !valorAutonomiaIgual(escopoAut[k], esperadoAut[k]) {
				divergenciasAut = append(divergenciasAut, k)
			}
		}
		if len(divergenciasAut) > 0 {
			return map[string]any{
				"status":             "contrato_invalido",
				"motivo":             "escopo_autorizacao_incompativel",
				"campos_divergentes": divergenciasAut,
			}, ExitUsoOuConfig
		}
	}

	observadoFinal := observado
	if opts.ModeloEfetivoPane != nil {
		obs, erroPane := conferirModeloPane(modeloEscolhido, *opts.ModeloEfetivoPane, executorFamilias, excecao)
		if erroPane != nil {
			return map[string]any{
				"status":                           "pane_divergente",
				"acao":                             "barrar_envio",
				"escolhido":                        escolhido,
				"observado":                        obs,
				"conferencia_pane":                 erroPane,
				"bloqueia_apenas_despacho_afetado": true,
				"propagar_para_outras_us":          false,
			}, ExitPaneDivergente
		}
		observadoFinal = obs
	}

	return map[string]any{
		"status":          "contrato_valido",
		"versao_contrato": VersaoContrato,
		"politica":        polContrato,
		"hash_politica":   hashPol,
		"papel":           papelContrato,
		"base":            baseContrato,
		"sha":             ptrStrOuNil(shaContrato),
		"escolhido":       escolhido,
		"observado":       observadoFinal,
	}, ExitOK
}

func valorAutonomiaIgual(atual, esperado any) bool {
	if expSlice, ok := esperado.([]string); ok {
		if atual == nil {
			return false
		}
		rawSlice, ok2 := asSlice(atual)
		if !ok2 {
			return false
		}
		if len(rawSlice) != len(expSlice) {
			return false
		}
		for i, item := range rawSlice {
			s, isStr := item.(string)
			if !isStr || s != expSlice[i] {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(atual, esperado)
}
