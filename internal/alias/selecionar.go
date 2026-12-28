package alias

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// OpcoesSelecionar representa todos os parâmetros de `orq alias selecionar`.
// Campos *string / *int distinguem "omitido" (nil) de "informado vazio/zero".
type OpcoesSelecionar struct {
	ConfigPath        string
	LocalConfigPath   string
	Politica          *string
	Papel             string
	Complexidade      string
	Risco             string
	Onda              *string
	Projeto           *string
	US                *string
	Rodada            *int
	Base              *string
	SHA               *string
	SHAEsperado       *string
	EscopoAutorizacao *string
	ExecutorAliases   []string
	ExecutorModelos   []string
	ExecutorFamilias  []string
	EscolhaAvulsa     *string
	ExcecaoAutorizada bool
	Autorizados       *string
	Indisponiveis     []string
	CotasEsgotadas    []string
	Agora             *string
	RevisorAtivo      *string
	ModeloEfetivoPane *string
	SaidaPath         string
	// AgoraPadrao permite injetar o relógio em testes quando Agora é nil; se zero, usa time.Now().UTC().
	AgoraPadrao time.Time
}

// InfoAlias representa um alias validado.
type InfoAlias struct {
	Alias     string
	Harness   string
	Modelo    string
	Esforco   string
	Familia   string
	CotaGrupo string
}

// ValidarAlias valida a definição de um alias no TOML.
func ValidarAlias(nome string, raw any) (*InfoAlias, string) {
	dados, ok := raw.(map[string]any)
	if !ok || dados == nil {
		return nil, "alias_invalido"
	}
	modelo := strings.TrimSpace(strCampo(dados, "modelo"))
	harness := strings.TrimSpace(strCampo(dados, "harness"))
	esforco := strings.TrimSpace(strCampo(dados, "esforco"))
	familiaDecl := strings.ToLower(strings.TrimSpace(strCampo(dados, "familia")))
	cotaGrupo := strings.TrimSpace(strCampo(dados, "cota_grupo"))

	if harness == "" {
		return nil, "harness_ausente"
	}
	if modelo == "" {
		return nil, "modelo_ausente"
	}
	if familiaDecl == "" {
		return nil, "familia_ausente"
	}
	if !familiasConhecidas[familiaDecl] {
		return nil, "familia_desconhecida"
	}

	familiaModelo := InferirFamiliaDoModelo(modelo)
	if familiaModelo == "" {
		return nil, "modelo_desconhecido"
	}
	if familiaModelo != familiaDecl {
		return nil, "familia_inconsistente"
	}
	if harness == "agy" && esforco != "" {
		return nil, "esforco_invalido_agy"
	}

	return &InfoAlias{
		Alias:     nome,
		Harness:   harness,
		Modelo:    modelo,
		Esforco:   esforco,
		Familia:   familiaDecl,
		CotaGrupo: cotaGrupo,
	}, ""
}

func infoParaMapa(info *InfoAlias) map[string]any {
	m := map[string]any{
		"alias":   info.Alias,
		"harness": info.Harness,
		"modelo":  info.Modelo,
		"esforco": info.Esforco,
		"familia": info.Familia,
	}
	if info.CotaGrupo != "" {
		m["cota_grupo"] = info.CotaGrupo
	}
	return m
}

type entradaIndisponivel struct {
	Motivo      string
	ReavaliarEm *string
}

func parseIndisponiveis(itens []string) map[string]entradaIndisponivel {
	mapa := map[string]entradaIndisponivel{}
	for _, item := range itens {
		parte := strings.TrimSpace(item)
		if parte == "" {
			continue
		}
		var reav *string
		if idx := strings.Index(parte, "@"); idx >= 0 {
			r := strings.TrimSpace(parte[idx+1:])
			parte = parte[:idx]
			if r != "" {
				reav = &r
			}
		}
		motivo := "cota_esgotada"
		nome := parte
		if idx := strings.Index(parte, "="); idx >= 0 {
			nome = parte[:idx]
			m := strings.TrimSpace(parte[idx+1:])
			if m != "" {
				motivo = m
			}
		}
		nome = strings.TrimSpace(nome)
		if nome != "" {
			mapa[nome] = entradaIndisponivel{Motivo: motivo, ReavaliarEm: reav}
		}
	}
	return mapa
}

func parseCotasEsgotadas(itens []string) map[string]*string {
	mapa := map[string]*string{}
	for _, item := range itens {
		parte := strings.TrimSpace(item)
		if parte == "" {
			continue
		}
		if idx := strings.Index(parte, "="); idx >= 0 {
			grupo := strings.TrimSpace(parte[:idx])
			r := strings.TrimSpace(parte[idx+1:])
			var reav *string
			if r != "" {
				reav = &r
			}
			mapa[grupo] = reav
		} else {
			mapa[parte] = nil
		}
	}
	return mapa
}

func cotaAindaEsgotada(reavaliarEm *string, agora time.Time) bool {
	if reavaliarEm == nil || *reavaliarEm == "" {
		return true
	}
	dtReav, ok := parseTimestamp(*reavaliarEm)
	if !ok {
		return true
	}
	return agora.Before(dtReav)
}

func encontrarSeletor(selecoes []any, papel, complexidade, risco string) map[string]any {
	for _, item := range selecoes {
		regra, ok := item.(map[string]any)
		if !ok || regra == nil {
			continue
		}
		if strCampo(regra, "papel") != papel {
			continue
		}
		regraComp := "*"
		if v, exists := regra["complexidade"]; exists && v != nil {
			regraComp = fmt.Sprintf("%v", v)
		}
		regraRisco := "*"
		if v, exists := regra["risco"]; exists && v != nil {
			regraRisco = fmt.Sprintf("%v", v)
		}
		if regraComp != "*" && regraComp != complexidade {
			continue
		}
		if regraRisco != "*" && regraRisco != risco {
			continue
		}
		return regra
	}
	return nil
}

func expandirListaCLI(itens []string) []string {
	var expandidos []string
	for _, item := range itens {
		if item == "" {
			expandidos = append(expandidos, "")
		} else if strings.Contains(item, ",") {
			for _, part := range strings.Split(item, ",") {
				expandidos = append(expandidos, strings.TrimSpace(part))
			}
		} else {
			expandidos = append(expandidos, item)
		}
	}
	return expandidos
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func resolverFamiliasExecutores(
	aliases map[string]any,
	executorAliases, executorModelos, executorFamiliasDecl []string,
) ([]string, string) {
	familias := make([]string, 0)

	for _, ea := range expandirListaCLI(executorAliases) {
		aliasLimpo := strings.TrimSpace(ea)
		raw, existe := aliases[aliasLimpo]
		if aliasLimpo == "" || !existe {
			return []string{}, "executor_alias_inexistente:" + ea
		}
		info, erro := ValidarAlias(aliasLimpo, raw)
		if erro != "" || info == nil {
			return []string{}, "executor_invalido:" + erro
		}
		if !containsStr(familias, info.Familia) {
			familias = append(familias, info.Familia)
		}
	}

	for _, em := range expandirListaCLI(executorModelos) {
		famMod := InferirFamiliaDoModelo(em)
		if famMod == "" {
			return []string{}, "executor_modelo_desconhecido:" + em
		}
		if !containsStr(familias, famMod) {
			familias = append(familias, famMod)
		}
	}

	for _, ef := range expandirListaCLI(executorFamiliasDecl) {
		famDecl := strings.ToLower(strings.TrimSpace(ef))
		if !familiasConhecidas[famDecl] {
			return []string{}, "executor_familia_desconhecida:" + ef
		}
		if !containsStr(familias, famDecl) {
			familias = append(familias, famDecl)
		}
	}

	return familias, ""
}

func strOuNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func ptrStrOuNil(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

func avaliarCandidato(
	nome string,
	aliases map[string]any,
	executorFamilias []string,
	autorizados map[string]bool,
	indisponiveis map[string]entradaIndisponivel,
	cotasEsgotadas map[string]*string,
	agora time.Time,
	excecaoAutorizada bool,
) (*InfoAlias, map[string]any) {
	raw, existe := aliases[nome]
	if nome == "" || !existe {
		return nil, map[string]any{
			"alias":        nome,
			"modelo":       nil,
			"familia":      nil,
			"motivo":       "alias_inexistente",
			"reavaliar_em": nil,
		}
	}

	info, erro := ValidarAlias(nome, raw)
	if erro != "" || info == nil {
		var mod, fam any
		if d, ok := raw.(map[string]any); ok {
			mod = strOuNil(strings.TrimSpace(strCampo(d, "modelo")))
			fam = strOuNil(strings.ToLower(strings.TrimSpace(strCampo(d, "familia"))))
		}
		return nil, map[string]any{
			"alias":        nome,
			"modelo":       mod,
			"familia":      fam,
			"motivo":       erro,
			"reavaliar_em": nil,
		}
	}

	if d, ok := raw.(map[string]any); ok {
		if disp, ok2 := d["disponivel"].(bool); ok2 && !disp {
			return nil, map[string]any{
				"alias":        nome,
				"modelo":       info.Modelo,
				"familia":      info.Familia,
				"motivo":       "indisponivel_config",
				"reavaliar_em": nil,
			}
		}
	}

	if autorizados != nil && !autorizados[nome] {
		return nil, map[string]any{
			"alias":        nome,
			"modelo":       info.Modelo,
			"familia":      info.Familia,
			"motivo":       "nao_autorizado_onda",
			"reavaliar_em": nil,
		}
	}

	if len(executorFamilias) > 0 && containsStr(executorFamilias, info.Familia) && !excecaoAutorizada {
		return nil, map[string]any{
			"alias":        nome,
			"modelo":       info.Modelo,
			"familia":      info.Familia,
			"motivo":       "mesma_familia_executor",
			"reavaliar_em": nil,
		}
	}

	if ind, ok := indisponiveis[nome]; ok {
		if cotaAindaEsgotada(ind.ReavaliarEm, agora) {
			return nil, map[string]any{
				"alias":        nome,
				"modelo":       info.Modelo,
				"familia":      info.Familia,
				"motivo":       ind.Motivo,
				"reavaliar_em": ptrStrOuNil(ind.ReavaliarEm),
			}
		}
	}

	if info.CotaGrupo != "" {
		if reav, ok := cotasEsgotadas[info.CotaGrupo]; ok {
			if cotaAindaEsgotada(reav, agora) {
				return nil, map[string]any{
					"alias":        nome,
					"modelo":       info.Modelo,
					"familia":      info.Familia,
					"motivo":       "cota_compartilhada_esgotada",
					"reavaliar_em": ptrStrOuNil(reav),
				}
			}
		}
	}

	return info, nil
}

func proximoReavaliar(descartes []map[string]any) any {
	type cand struct {
		dt  time.Time
		raw string
	}
	var candidatos []cand
	var outros []string
	for _, d := range descartes {
		reav, ok := d["reavaliar_em"].(string)
		if !ok || reav == "" {
			continue
		}
		if dt, ok2 := parseTimestamp(reav); ok2 {
			candidatos = append(candidatos, cand{dt: dt, raw: reav})
		} else {
			outros = append(outros, reav)
		}
	}
	if len(candidatos) > 0 {
		sort.SliceStable(candidatos, func(i, j int) bool {
			return candidatos[i].dt.Before(candidatos[j].dt)
		})
		return candidatos[0].raw
	}
	if len(outros) > 0 {
		return outros[0]
	}
	return nil
}

func conferirModeloPane(
	modeloEscolhido string,
	modeloPane string,
	executorFamilias []string,
	excecaoAutorizada bool,
) (map[string]any, map[string]any) {
	paneLimpo := strings.TrimSpace(modeloPane)
	famPane := InferirFamiliaDoModelo(paneLimpo)
	if famPane == "" {
		erro := map[string]any{
			"motivo":              "modelo_pane_desconhecido",
			"modelo_efetivo_pane": paneLimpo,
			"modelo_esperado":     modeloEscolhido,
		}
		obs := map[string]any{
			"conferido":   true,
			"modelo":      strOuNil(paneLimpo),
			"familia":     nil,
			"divergencia": true,
			"motivo":      "modelo_pane_desconhecido",
		}
		return obs, erro
	}
	if len(executorFamilias) > 0 && containsStr(executorFamilias, famPane) && !excecaoAutorizada {
		var execFam any
		if len(executorFamilias) == 1 {
			execFam = executorFamilias[0]
		}
		erro := map[string]any{
			"motivo":              "modelo_pane_mesma_familia_executor",
			"modelo_efetivo_pane": paneLimpo,
			"familia_pane":        famPane,
			"executor_familia":    execFam,
			"executor_familias":   executorFamilias,
		}
		obs := map[string]any{
			"conferido":   true,
			"modelo":      paneLimpo,
			"familia":     famPane,
			"divergencia": true,
			"motivo":      "modelo_pane_mesma_familia_executor",
		}
		return obs, erro
	}
	if !strings.EqualFold(paneLimpo, modeloEscolhido) {
		erro := map[string]any{
			"motivo":              "modelo_pane_divergente",
			"modelo_efetivo_pane": paneLimpo,
			"modelo_esperado":     modeloEscolhido,
		}
		obs := map[string]any{
			"conferido":   true,
			"modelo":      paneLimpo,
			"familia":     famPane,
			"divergencia": true,
			"motivo":      "modelo_pane_divergente",
		}
		return obs, erro
	}
	obs := map[string]any{
		"conferido":   true,
		"modelo":      paneLimpo,
		"familia":     famPane,
		"divergencia": false,
		"motivo":      nil,
	}
	return obs, nil
}

func construirEscopoAutorizacao(
	config map[string]any,
	projeto string,
	autorizados map[string]bool,
	excecaoUsada bool,
	escopoDeclarado *string,
) map[string]any {
	aut := extrairAutonomiaEfetiva(config, projeto)
	var aliasesAut any
	if autorizados != nil {
		lista := make([]string, 0, len(autorizados))
		for a := range autorizados {
			lista = append(lista, a)
		}
		sort.Strings(lista)
		aliasesAut = lista
	}
	var modoAut any
	if v, ok := aut["modo_autonomo"]; ok {
		modoAut = v
	}
	var escopoVal any
	if escopoDeclarado != nil {
		escopoVal = strings.TrimSpace(*escopoDeclarado)
	}
	return map[string]any{
		"escopo":                 escopoVal,
		"aliases_autorizados":    aliasesAut,
		"excecao_familia":        excecaoUsada,
		"modo_autonomo":          modoAut,
		"acoes_automaticas":      asStringSlice(aut["acoes_automaticas"]),
		"merge_automatico":       asStringSlice(aut["merge_automatico"]),
		"transicoes_automaticas": asStringSlice(aut["transicoes_automaticas"]),
	}
}

// Selecionar executa a seleção de alias e emissão do contrato JSON, devolvendo o mapa de resposta e o código de saída.
func Selecionar(opts OpcoesSelecionar) (map[string]any, int) {
	if opts.LocalConfigPath != "" && opts.ConfigPath == "" {
		return map[string]any{"status": "erro_uso", "erro": "--local-config exige --config"}, ExitUsoOuConfig
	}
	if opts.ConfigPath == "" {
		return map[string]any{"status": "erro_uso", "erro": "--config é obrigatório"}, ExitUsoOuConfig
	}

	config, err := CarregarConfig(opts.ConfigPath, opts.LocalConfigPath)
	if err != nil {
		return map[string]any{"status": "erro_config", "erro": err.Error()}, ExitUsoOuConfig
	}

	if opts.Papel == "" {
		return map[string]any{"status": "erro_uso", "erro": "--papel é obrigatório"}, ExitUsoOuConfig
	}
	switch opts.Papel {
	case "implementacao", "revisao", "planejamento":
	default:
		return map[string]any{"status": "erro_uso", "erro": fmt.Sprintf("--papel inválido: %s (use implementacao, revisao ou planejamento)", opts.Papel)}, ExitUsoOuConfig
	}

	if opts.Rodada != nil && *opts.Rodada < 1 {
		return map[string]any{"status": "erro_uso", "erro": "--rodada deve ser >= 1"}, ExitUsoOuConfig
	}

	var shaLimpo *string
	if opts.SHA != nil {
		s := strings.TrimSpace(*opts.SHA)
		if !reSHA.MatchString(s) {
			return map[string]any{"status": "erro_uso", "erro": fmt.Sprintf("--sha inválido: %s", *opts.SHA)}, ExitUsoOuConfig
		}
		shaLimpo = &s
	}

	var shaEsperadoLimpo *string
	if opts.SHAEsperado != nil {
		s := strings.TrimSpace(*opts.SHAEsperado)
		if !reSHA.MatchString(s) {
			return map[string]any{"status": "erro_uso", "erro": fmt.Sprintf("--sha-esperado inválido: %s", *opts.SHAEsperado)}, ExitUsoOuConfig
		}
		shaEsperadoLimpo = &s
	}

	if opts.EscopoAutorizacao != nil {
		ea := *opts.EscopoAutorizacao
		if strings.ContainsAny(ea, "\n\r") || len([]rune(ea)) > 240 {
			return map[string]any{
				"status": "erro_uso",
				"erro":   "--escopo-autorizacao deve ser uma descrição curta de uma linha (<= 240 chars)",
			}, ExitUsoOuConfig
		}
	}

	politica, erroPol := ResolverPolitica(config, opts.Politica)
	if erroPol != "" || politica == "" {
		return map[string]any{"status": "erro_config", "motivo": "politica_desconhecida", "erro": erroPol}, ExitUsoOuConfig
	}

	aliasesRaw, aliasesOK := config["aliases"]
	var aliases map[string]any
	if !aliasesOK {
		aliases = map[string]any{}
	} else {
		m, ok := aliasesRaw.(map[string]any)
		if !ok {
			return map[string]any{"status": "erro_config", "erro": "aliases ou selecao com formato inválido"}, ExitUsoOuConfig
		}
		aliases = m
	}

	selecoesRaw, selecoesOK := config["selecao"]
	var selecoes []any
	if !selecoesOK {
		selecoes = []any{}
	} else {
		s, ok := asSlice(selecoesRaw)
		if !ok {
			return map[string]any{"status": "erro_config", "erro": "aliases ou selecao com formato inválido"}, ExitUsoOuConfig
		}
		selecoes = s
	}

	var agora time.Time
	if opts.Agora != nil {
		dt, ok := parseTimestamp(*opts.Agora)
		if !ok {
			return map[string]any{"status": "erro_uso", "erro": fmt.Sprintf("--agora inválido: %s", *opts.Agora)}, ExitUsoOuConfig
		}
		agora = dt
	} else if !opts.AgoraPadrao.IsZero() {
		agora = opts.AgoraPadrao.UTC()
	} else {
		agora = time.Now().UTC()
	}

	projetoStr := ""
	if opts.Projeto != nil {
		projetoStr = *opts.Projeto
	}

	var baseResolvida any
	if opts.Base != nil {
		baseResolvida = *opts.Base
	} else if projetoStr != "" {
		if projetos, ok := config["projetos"].(map[string]any); ok {
			if projCfg, ok2 := projetos[projetoStr].(map[string]any); ok2 {
				if bb, ok3 := projCfg["branch_base"].(string); ok3 {
					if trimmed := strings.TrimSpace(bb); trimmed != "" {
						baseResolvida = trimmed
					}
				}
			}
		}
	}

	hashPolitica, err := CalcularHashPolitica(config, politica, projetoStr)
	if err != nil {
		return map[string]any{"status": "erro_config", "erro": err.Error()}, ExitUsoOuConfig
	}

	var rodadaVal any
	if opts.Rodada != nil {
		rodadaVal = *opts.Rodada
	}

	// Detecção de alteração de SHA antes do despacho.
	if shaEsperadoLimpo != nil && (shaLimpo == nil || !strings.EqualFold(*shaLimpo, *shaEsperadoLimpo)) {
		resp := map[string]any{
			"versao_contrato":                  VersaoContrato,
			"politica":                         politica,
			"hash_politica":                    hashPolitica,
			"status":                           "sha_alterado",
			"acao":                             "revalidar_despacho",
			"onda":                             ptrStrOuNil(opts.Onda),
			"projeto":                          ptrStrOuNil(opts.Projeto),
			"us":                               ptrStrOuNil(opts.US),
			"papel":                            opts.Papel,
			"rodada":                           rodadaVal,
			"base":                             baseResolvida,
			"sha":                              ptrStrOuNil(shaLimpo),
			"sha_esperado":                     *shaEsperadoLimpo,
			"bloqueia_apenas_despacho_afetado": true,
			"propagar_para_outras_us":          false,
		}
		if opts.SaidaPath != "" {
			if err := GravarJSONAtomico(opts.SaidaPath, resp); err != nil {
				return map[string]any{"status": "erro_uso", "erro": err.Error()}, ExitUsoOuConfig
			}
		}
		return resp, ExitDespachoStale
	}

	executorFamilias := make([]string, 0)
	if opts.Papel == "revisao" || len(opts.ExecutorAliases) > 0 || len(opts.ExecutorModelos) > 0 || len(opts.ExecutorFamilias) > 0 {
		var erroExec string
		executorFamilias, erroExec = resolverFamiliasExecutores(aliases, opts.ExecutorAliases, opts.ExecutorModelos, opts.ExecutorFamilias)
		if erroExec == "" && opts.Papel == "revisao" && len(executorFamilias) == 0 {
			erroExec = "executor_nao_informado"
		}
		if erroExec != "" {
			return map[string]any{
				"versao_contrato":         VersaoContrato,
				"politica":                politica,
				"hash_politica":           hashPolitica,
				"status":                  "par_invalido",
				"papel":                   opts.Papel,
				"motivo":                  erroExec,
				"propagar_para_outras_us": false,
			}, ExitParInvalido
		}
	}

	var executorFamilia any
	if len(executorFamilias) == 1 {
		executorFamilia = executorFamilias[0]
	}

	var autorizados map[string]bool
	if opts.Autorizados != nil {
		autorizados = map[string]bool{}
		for _, part := range strings.Split(*opts.Autorizados, ",") {
			if s := strings.TrimSpace(part); s != "" {
				autorizados[s] = true
			}
		}
	}

	indisponiveis := parseIndisponiveis(opts.Indisponiveis)
	cotasEsgotadas := parseCotasEsgotadas(opts.CotasEsgotadas)

	complexidade := opts.Complexidade
	if complexidade == "" {
		complexidade = "*"
	}
	risco := opts.Risco
	if risco == "" {
		risco = "*"
	}

	seletor := encontrarSeletor(selecoes, opts.Papel, complexidade, risco)
	cadeia := make([]string, 0)
	if seletor != nil {
		if principal, ok := seletor["alias"].(string); ok {
			if p := strings.TrimSpace(principal); p != "" {
				cadeia = append(cadeia, p)
			}
		}
		for _, fb := range asStringSlice(seletor["fallback"]) {
			f := strings.TrimSpace(fb)
			if f != "" && !containsStr(cadeia, f) {
				cadeia = append(cadeia, f)
			}
		}
	}

	descartes := make([]map[string]any, 0)
	var escolhido *InfoAlias
	acao := "selecionar"
	excecaoUsada := false

	// 1. Escolha avulsa explícita.
	if opts.EscolhaAvulsa != nil {
		escolhaLimpa := strings.TrimSpace(*opts.EscolhaAvulsa)
		info, descarte := avaliarCandidato(
			escolhaLimpa, aliases, executorFamilias, autorizados,
			indisponiveis, cotasEsgotadas, agora, opts.ExcecaoAutorizada,
		)
		if info != nil {
			escolhido = info
			excecaoUsada = opts.ExcecaoAutorizada && len(executorFamilias) > 0 && containsStr(executorFamilias, info.Familia)
		} else {
			descartes = append(descartes, descarte)
			alternativasValidas := make([]string, 0)
			for _, cand := range cadeia {
				if cand == escolhaLimpa {
					continue
				}
				altInfo, altDescarte := avaliarCandidato(
					cand, aliases, executorFamilias, autorizados,
					indisponiveis, cotasEsgotadas, agora, false,
				)
				if altInfo != nil {
					alternativasValidas = append(alternativasValidas, cand)
				} else if altDescarte != nil {
					descartes = append(descartes, altDescarte)
				}
			}
			motivo, _ := descarte["motivo"].(string)
			exigeDecisao := motivo == "mesma_familia_executor" || motivo == "nao_autorizado_onda"
			statusErro := "par_invalido"
			if exigeDecisao {
				statusErro = "conflito_escolha_avulsa"
			}
			return map[string]any{
				"versao_contrato":         VersaoContrato,
				"politica":                politica,
				"hash_politica":           hashPolitica,
				"status":                  statusErro,
				"papel":                   opts.Papel,
				"executor_familia":        executorFamilia,
				"executor_familias":       executorFamilias,
				"escolha_avulsa":          *opts.EscolhaAvulsa,
				"exige_decisao_explicita": exigeDecisao,
				"descartes":               descartes,
				"alternativas_validas":    alternativasValidas,
				"proximo_reavaliar_em":    proximoReavaliar(descartes),
				"propagar_para_outras_us": false,
			}, ExitParInvalido
		}
	}

	// 2. Revisor ativo na story.
	if escolhido == nil && opts.RevisorAtivo != nil {
		revisorAtivoLimpo := strings.TrimSpace(*opts.RevisorAtivo)
		if revisorAtivoLimpo == "" {
			return map[string]any{"status": "erro_uso", "erro": "--revisor-ativo vazio"}, ExitUsoOuConfig
		}
		infoAtivo, descarteAtivo := avaliarCandidato(
			revisorAtivoLimpo, aliases, executorFamilias, autorizados,
			indisponiveis, cotasEsgotadas, agora, opts.ExcecaoAutorizada,
		)
		if infoAtivo != nil {
			escolhido = infoAtivo
			acao = "manter_ativo"
			excecaoUsada = opts.ExcecaoAutorizada && len(executorFamilias) > 0 && containsStr(executorFamilias, infoAtivo.Familia)
		} else {
			descarteAtivo["revisor_ativo"] = true
			descartes = append(descartes, descarteAtivo)
			acao = "trocar"
		}
	}

	// 3. Cadeia de seleção.
	if escolhido == nil {
		if seletor == nil {
			return map[string]any{
				"status": "erro_config",
				"erro":   fmt.Sprintf("nenhum seletor compatível para papel=%s", opts.Papel),
			}, ExitUsoOuConfig
		}
		for _, cand := range cadeia {
			if opts.RevisorAtivo != nil && cand == strings.TrimSpace(*opts.RevisorAtivo) {
				continue
			}
			info, descarte := avaliarCandidato(
				cand, aliases, executorFamilias, autorizados,
				indisponiveis, cotasEsgotadas, agora, false,
			)
			if info != nil {
				escolhido = info
				break
			}
			descartes = append(descartes, descarte)
		}
	}

	escopoAut := construirEscopoAutorizacao(config, projetoStr, autorizados, excecaoUsada, opts.EscopoAutorizacao)

	if escolhido == nil {
		statusPend := "indisponivel"
		if opts.Papel == "revisao" {
			statusPend = "revisao_pendente"
		}
		resp := map[string]any{
			"versao_contrato":                      VersaoContrato,
			"politica":                             politica,
			"hash_politica":                        hashPolitica,
			"status":                               statusPend,
			"acao":                                 "deixar_pendente_e_avancar_independentes",
			"onda":                                 ptrStrOuNil(opts.Onda),
			"projeto":                              ptrStrOuNil(opts.Projeto),
			"us":                                   ptrStrOuNil(opts.US),
			"papel":                                opts.Papel,
			"rodada":                               rodadaVal,
			"base":                                 baseResolvida,
			"sha":                                  ptrStrOuNil(shaLimpo),
			"escopo_autorizacao":                   escopoAut,
			"executor_familia":                     executorFamilia,
			"executor_familias":                    executorFamilias,
			"liberar_capacidade":                   true,
			"avancar_us_independentes":             true,
			"exige_decisao_explicita_para_excecao": true,
			"descartes":                            descartes,
			"proximo_reavaliar_em":                 proximoReavaliar(descartes),
			"propagar_para_outras_us":              false,
			"bloqueia_apenas_despacho_afetado":     true,
		}
		if opts.SaidaPath != "" {
			if err := GravarJSONAtomico(opts.SaidaPath, resp); err != nil {
				return map[string]any{"status": "erro_uso", "erro": err.Error()}, ExitUsoOuConfig
			}
		}
		return resp, ExitIndisponivel
	}

	escolhidoMapa := infoParaMapa(escolhido)

	// 4. Conferência do modelo efetivo do pane antes do envio.
	observado := map[string]any{
		"conferido":   false,
		"modelo":      nil,
		"familia":     nil,
		"divergencia": false,
		"motivo":      nil,
	}
	if opts.ModeloEfetivoPane != nil {
		obs, erroPane := conferirModeloPane(escolhido.Modelo, *opts.ModeloEfetivoPane, executorFamilias, excecaoUsada)
		observado = obs
		if erroPane != nil {
			resp := map[string]any{
				"versao_contrato":                  VersaoContrato,
				"politica":                         politica,
				"hash_politica":                    hashPolitica,
				"status":                           "pane_divergente",
				"acao":                             "barrar_envio",
				"onda":                             ptrStrOuNil(opts.Onda),
				"projeto":                          ptrStrOuNil(opts.Projeto),
				"us":                               ptrStrOuNil(opts.US),
				"papel":                            opts.Papel,
				"rodada":                           rodadaVal,
				"base":                             baseResolvida,
				"sha":                              ptrStrOuNil(shaLimpo),
				"escopo_autorizacao":               escopoAut,
				"executor_familia":                 executorFamilia,
				"executor_familias":                executorFamilias,
				"escolhido":                        escolhidoMapa,
				"observado":                        observado,
				"conferencia_pane":                 erroPane,
				"descartes":                        descartes,
				"proximo_reavaliar_em":             proximoReavaliar(descartes),
				"propagar_para_outras_us":          false,
				"bloqueia_apenas_despacho_afetado": true,
			}
			if opts.SaidaPath != "" {
				if err := GravarJSONAtomico(opts.SaidaPath, resp); err != nil {
					return map[string]any{"status": "erro_uso", "erro": err.Error()}, ExitUsoOuConfig
				}
			}
			return resp, ExitPaneDivergente
		}
	}

	saida := map[string]any{
		"versao_contrato":                  VersaoContrato,
		"politica":                         politica,
		"hash_politica":                    hashPolitica,
		"status":                           "selecionado",
		"acao":                             acao,
		"onda":                             ptrStrOuNil(opts.Onda),
		"projeto":                          ptrStrOuNil(opts.Projeto),
		"us":                               ptrStrOuNil(opts.US),
		"papel":                            opts.Papel,
		"rodada":                           rodadaVal,
		"base":                             baseResolvida,
		"sha":                              ptrStrOuNil(shaLimpo),
		"escopo_autorizacao":               escopoAut,
		"executor_familia":                 executorFamilia,
		"executor_familias":                executorFamilias,
		"escolhido":                        escolhidoMapa,
		"observado":                        observado,
		"descartes":                        descartes,
		"proximo_reavaliar_em":             proximoReavaliar(descartes),
		"propagar_para_outras_us":          false,
		"bloqueia_apenas_despacho_afetado": false,
	}
	if excecaoUsada {
		saida["excecao_familia"] = true
	}
	if opts.SaidaPath != "" {
		if err := GravarJSONAtomico(opts.SaidaPath, saida); err != nil {
			return map[string]any{"status": "erro_uso", "erro": err.Error()}, ExitUsoOuConfig
		}
	}
	return saida, ExitOK
}
