package alias

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// CarregarConfig lê o arquivo TOML principal e mescla opcionalmente o arquivo local.
func CarregarConfig(configPath, localConfigPath string) (map[string]any, error) {
	dados, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	if err := toml.Unmarshal(dados, &cfg); err != nil {
		return nil, err
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	if localConfigPath != "" {
		locDados, err := os.ReadFile(localConfigPath)
		if err != nil {
			return nil, err
		}
		var locCfg map[string]any
		if err := toml.Unmarshal(locDados, &locCfg); err != nil {
			return nil, err
		}
		cfg = mesclarConfig(cfg, locCfg)
	}
	return cfg, nil
}

// mesclarConfig mescla tabelas por nome e campos por chave; listas substituem a anterior.
func mesclarConfig(base, local map[string]any) map[string]any {
	res := make(map[string]any, len(base))
	for k, v := range base {
		res[k] = v
	}
	for k, v := range local {
		vMap, vIsMap := v.(map[string]any)
		bMap, bIsMap := res[k].(map[string]any)
		if vIsMap && bIsMap {
			res[k] = mesclarConfig(bMap, vMap)
		} else {
			res[k] = v
		}
	}
	return res
}

// ResolverPolitica resolve e valida o identificador da política (CLI > raiz > [coordenador] > padrão).
func ResolverPolitica(config map[string]any, politicaCLI *string) (string, string) {
	if politicaCLI != nil {
		p := strings.TrimSpace(*politicaCLI)
		if p == "" || !politicasConhecidas[p] {
			return "", "politica_desconhecida:" + *politicaCLI
		}
		return p, ""
	}
	origem, existe := config["politica"]
	if !existe || origem == nil {
		if coord, ok := config["coordenador"].(map[string]any); ok {
			if p, ok2 := coord["politica"]; ok2 && p != nil {
				origem = p
				existe = true
			}
		}
	}
	if !existe || origem == nil {
		return PoliticaPadrao, ""
	}
	s, ok := origem.(string)
	if !ok || !politicasConhecidas[strings.TrimSpace(s)] {
		return "", fmt.Sprintf("politica_desconhecida:%v", origem)
	}
	return strings.TrimSpace(s), ""
}

// extrairAutonomiaEfetiva extrai apenas campos não sensíveis de [autonomia] com sobrescrita por projeto.
func extrairAutonomiaEfetiva(config map[string]any, projeto string) map[string]any {
	chaves := []string{
		"modo_autonomo",
		"transicoes_automaticas",
		"merge_automatico",
		"acoes_automaticas",
	}
	efetiva := map[string]any{}
	if base, ok := config["autonomia"].(map[string]any); ok {
		for _, k := range chaves {
			if v, ok2 := base[k]; ok2 {
				efetiva[k] = normalizarValorJSON(v)
			}
		}
	}
	if projeto != "" {
		if projetos, ok := config["projetos"].(map[string]any); ok {
			if projCfg, ok2 := projetos[projeto].(map[string]any); ok2 {
				if aut, ok3 := projCfg["autonomia"].(map[string]any); ok3 {
					for _, k := range chaves {
						if v, ok4 := aut[k]; ok4 {
							efetiva[k] = normalizarValorJSON(v)
						}
					}
				}
			}
		}
	}
	return efetiva
}

func normalizarValorJSON(v any) any {
	switch t := v.(type) {
	case []any:
		if t == nil {
			return []any{}
		}
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizarValorJSON(item)
		}
		return out
	case map[string]any:
		if t == nil {
			return map[string]any{}
		}
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalizarValorJSON(val)
		}
		return out
	default:
		return v
	}
}

// CalcularHashPolitica calcula SHA-256 determinístico apenas dos campos não sensíveis da política.
func CalcularHashPolitica(config map[string]any, politica, projeto string) (string, error) {
	aliasesLimpos := map[string]map[string]any{}
	if aliasesRaw, ok := config["aliases"].(map[string]any); ok {
		nomes := make([]string, 0, len(aliasesRaw))
		for nome := range aliasesRaw {
			nomes = append(nomes, nome)
		}
		sort.Strings(nomes)
		chavesAlias := []string{"harness", "modelo", "familia", "esforco", "ambiente", "cota_grupo", "disponivel"}
		for _, nome := range nomes {
			dados, ok2 := aliasesRaw[nome].(map[string]any)
			if !ok2 {
				continue
			}
			limpo := map[string]any{}
			for _, k := range chavesAlias {
				if v, ok3 := dados[k]; ok3 {
					limpo[k] = normalizarValorJSON(v)
				}
			}
			aliasesLimpos[nome] = limpo
		}
	}

	selecoesLimpas := make([]map[string]any, 0)
	if selecoesRaw, ok := asSlice(config["selecao"]); ok {
		chavesSel := []string{"papel", "complexidade", "risco", "alias", "fallback"}
		for _, item := range selecoesRaw {
			regra, ok2 := item.(map[string]any)
			if !ok2 {
				continue
			}
			limpa := map[string]any{}
			for _, k := range chavesSel {
				if v, ok3 := regra[k]; ok3 {
					limpa[k] = normalizarValorJSON(v)
				}
			}
			selecoesLimpas = append(selecoesLimpas, limpa)
		}
	}

	payload := map[string]any{
		"versao_contrato": VersaoContrato,
		"politica":        politica,
		"aliases":         aliasesLimpos,
		"selecao":         selecoesLimpas,
		"autonomia":       extrairAutonomiaEfetiva(config, projeto),
	}
	canonico, err := marshalCanonico(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonico)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// marshalCanonico serializa JSON compacto com chaves ordenadas e sem escape de HTML,
// equivalente a json.dumps(payload, sort_keys=True, separators=(",", ":"), ensure_ascii=False).
func marshalCanonico(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	return b, nil
}

// GravarJSONAtomico grava dados em JSON indentado de forma atômica (temp + fsync + rename).
func GravarJSONAtomico(caminho string, dados any) error {
	dir := filepath.Dir(caminho)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(dados); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(caminho)+".*.tmp")
	if err != nil {
		return err
	}
	tmpNome := tmp.Name()
	limpar := true
	defer func() {
		if limpar {
			_ = os.Remove(tmpNome)
		}
	}()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpNome, caminho); err != nil {
		return err
	}
	limpar = false
	return nil
}

func parseTimestamp(valor string) (time.Time, bool) {
	texto := strings.TrimSpace(valor)
	if texto == "" {
		return time.Time{}, false
	}
	layoutsComFuso := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
	}
	for _, l := range layoutsComFuso {
		if t, err := time.Parse(l, texto); err == nil {
			return t, true
		}
	}
	layoutsSemFuso := []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, l := range layoutsSemFuso {
		if t, err := time.ParseInLocation(l, texto, time.UTC); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func asSlice(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	switch s := v.(type) {
	case []any:
		return s, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, item := range s {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}

func asStringSlice(v any) []string {
	slice, ok := asSlice(v)
	if !ok {
		if ss, ok2 := v.([]string); ok2 {
			out := make([]string, len(ss))
			copy(out, ss)
			return out
		}
		return []string{}
	}
	out := make([]string, 0, len(slice))
	for _, item := range slice {
		if s, ok2 := item.(string); ok2 {
			out = append(out, s)
		}
	}
	return out
}

func strCampo(m map[string]any, chave string) string {
	v, ok := m[chave]
	if !ok || v == nil {
		return ""
	}
	if s, ok2 := v.(string); ok2 {
		return s
	}
	return fmt.Sprintf("%v", v)
}
