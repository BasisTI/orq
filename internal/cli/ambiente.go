package cli

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// ArquivoAmbientePlugin é o arquivo, no diretório de configuração do plugin
// ($HERDR_PLUGIN_CONFIG_DIR, o de `herdr plugin config-dir orq`), com variáveis ORQ_* para o
// daemon, as ações e os panes do plugin e para os comandos do terminal. As ações, o startup e
// os panes rodam com o ambiente do servidor do Herdr, não com o do shell; sem este arquivo, não
// há como apontar ORQ_STATE_DIR ou ORQ_TAIGA_BIN para eles.
const ArquivoAmbientePlugin = "orq.env"

// DirConfigPlugin é o diretório de configuração do plugin orq. Com HERDR_PLUGIN_CONFIG_DIR
// (o Herdr o define para o que dispara), vale ele. Sem ele, a regra do Herdr 0.9.3 para
// `herdr plugin config-dir orq`, sem chamar o Herdr: $XDG_CONFIG_HOME/herdr/plugins/config/orq
// e, sem XDG_CONFIG_HOME, $HOME/.config/herdr/plugins/config/orq. HERDR_CONFIG_PATH não conta:
// ele só move o config.toml. O Herdr aceita um XDG_CONFIG_HOME relativo ou vazio e então
// devolve um caminho relativo ao diretório corrente; aqui eles são ignorados (vale o HOME),
// porque o resultado dependeria de onde o comando roda. Sem HOME, devolve "".
func DirConfigPlugin(env func(string) string) string {
	if dir := env("HERDR_PLUGIN_CONFIG_DIR"); dir != "" {
		return dir
	}
	if x := env("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "herdr", "plugins", "config", IDPlugin)
	}
	if home := env("HOME"); home != "" {
		return filepath.Join(home, ".config", "herdr", "plugins", "config", IDPlugin)
	}
	return ""
}

// comAmbientePlugin devolve env completado pelo orq.env de DirConfigPlugin. O arquivo só
// fornece variáveis ORQ_* e não sobrescreve o que o processo já tem: o ambiente explícito vale
// mais que o arquivo.
func comAmbientePlugin(env func(string) string) func(string) string {
	e, _ := ambientePlugin(env)
	return e
}

// aoLerConfigPlugin, quando definido por testes, recebe o diretório resolvido por ambientePlugin
// na hora da leitura do orq.env. Se devolver erro, a leitura é interrompida. Em produção é nil.
var aoLerConfigPlugin func(dir string) error

// DirConfigXDG devolve o diretório XDG próprio do orq ($XDG_CONFIG_HOME/orq ou ~/.config/orq),
// usado como fonte preferencial de orq.env no Herdr Desktop (D3 + A7).
func DirConfigXDG(env func(string) string) string {
	if x := env("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "orq")
	}
	if home := env("HOME"); home != "" {
		return filepath.Join(home, ".config", "orq")
	}
	return ""
}

// ambientePlugin resolve a precedência estrita de orq.env (A7 + D3):
//
//	variáveis do processo > $XDG_CONFIG_HOME/orq/orq.env (~/.config/orq/orq.env) > orq.env legado do plugin.
//
// Impede mistura silenciosa de perfis: se o arquivo XDG define ORQ_SERVIDOR_URL (ou ORQ_TOKEN_MAQUINA),
// não herda o par correspondente do arquivo legado do plugin.
func ambientePlugin(env func(string) string) (func(string) string, map[string]string) {
	extra := map[string]string{}
	dirXDG := DirConfigXDG(env)
	var xdgVars map[string]string
	if dirXDG != "" {
		xdgVars = lerAmbientePlugin(filepath.Join(dirXDG, ArquivoAmbientePlugin))
	}
	dirLegado := DirConfigPlugin(env)
	var legadoVars map[string]string
	if dirLegado != "" {
		if aoLerConfigPlugin != nil {
			if err := aoLerConfigPlugin(dirLegado); err != nil {
				dirLegado = ""
			}
		}
		if dirLegado != "" {
			legadoVars = lerAmbientePlugin(filepath.Join(dirLegado, ArquivoAmbientePlugin))
		}
	}
	urlProc := strings.TrimSpace(env("ORQ_SERVIDOR_URL"))
	// Evita mistura silenciosa entre credencial (ORQ_TOKEN_MAQUINA) e URL (ORQ_SERVIDOR_URL)
	// de perfis diferentes entre processo, XDG e plugin legado (A7 + B8).
	xdgDefinePerfil := xdgVars["ORQ_SERVIDOR_URL"] != "" || xdgVars["ORQ_TOKEN_MAQUINA"] != ""
	for k, v := range legadoVars {
		if xdgDefinePerfil && (k == "ORQ_SERVIDOR_URL" || k == "ORQ_TOKEN_MAQUINA") {
			continue
		}
		if k == "ORQ_TOKEN_MAQUINA" && urlProc != "" && legadoVars["ORQ_SERVIDOR_URL"] != "" && strings.TrimSpace(legadoVars["ORQ_SERVIDOR_URL"]) != urlProc {
			continue
		}
		extra[k] = v
	}
	for k, v := range xdgVars {
		if k == "ORQ_TOKEN_MAQUINA" && urlProc != "" && xdgVars["ORQ_SERVIDOR_URL"] != "" && strings.TrimSpace(xdgVars["ORQ_SERVIDOR_URL"]) != urlProc {
			continue
		}
		extra[k] = v
	}
	if len(extra) == 0 {
		return env, nil
	}
	return func(k string) string {
		if v := env(k); v != "" {
			return v
		}
		return extra[k]
	}, extra
}

// lerAmbientePlugin lê linhas CHAVE=valor; linha vazia e # são ignoradas, como chave que não
// começa com ORQ_. Aspas simples ou duplas em volta do valor são tiradas. Não há expansão.
// Arquivo ausente ou ilegível é o mesmo que vazio.
func lerAmbientePlugin(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		l = strings.TrimPrefix(l, "export ")
		k, v, ok := strings.Cut(l, "=")
		k = strings.TrimSpace(k)
		if !ok || (!strings.HasPrefix(k, "ORQ_") && k != "HC_SESSION") {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		m[k] = v
	}
	return m
}
