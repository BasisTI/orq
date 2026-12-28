package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/output"
	"github.com/spf13/cobra"
)

var (
	reSlugPendAbrir = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	reTGPendAbrir   = regexp.MustCompile(`^TG-[1-9][0-9]*$`)
)

// ResultadoPendAbrir é a saída estruturada de `orq pend abrir`.
type ResultadoPendAbrir struct {
	Estado  string `json:"estado"`
	Arquivo string `json:"arquivo"`
	ID      string `json:"id,omitempty"`
	Chave   string `json:"chave,omitempty"`
	URL     string `json:"url,omitempty"`
	Erro    string `json:"erro,omitempty"`
}

func (a *App) pendAbrirCmd() *cobra.Command {
	var limiteS int
	cmd := &cobra.Command{
		Use:   "abrir <dir_pendencias> <slug> [limite_s]",
		Short: "Move .<slug>.md.tmp para <slug>.md e aguarda o daemon registrar a pendência",
		Long: `Abre uma pendência pelo arquivo (substituindo espera-pendencia-registrada.sh) e espera o
daemon do orq registrá-la:
  - 0: registrada (<slug>.registrada.json)
  - 1: recusada pelo daemon (<slug>.erro.txt)
  - 2: erro de uso, slug/caminho fora da regra, arquivo ausente, falha no mv ou .registrada.json ilegível
  - 3: limite esgotado sem registro (daemon parado ou fora da raiz)

Não responde nem resolve pendências.`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			dirArg := args[0]
			slug := args[1]
			if len(args) == 3 {
				if cmd.Flags().Changed("limite-s") {
					return usoErr("informe o limite por argumento posicional ou por --limite-s, não ambos")
				}
				v, err := parseInteiroLimite(args[2], 0, 7200)
				if err != nil {
					return usoErr("limite_s deve ser inteiro de 0 a 7200: %s", args[2])
				}
				limiteS = v
			} else if limiteS < 0 || limiteS > 7200 {
				return usoErr("--limite-s deve ser de 0 a 7200: %d", limiteS)
			}

			if !reSlugPendAbrir.MatchString(slug) {
				return usoErr("slug inválido: use ^[a-z0-9][a-z0-9_-]{0,63}$ (minúsculas, dígitos, - e _, até 64; sem extensão): %s", slug)
			}
			info, err := os.Stat(dirArg)
			if err != nil || !info.IsDir() {
				return usoErr("diretório inexistente: %s", dirArg)
			}
			dirAbs, err := filepath.Abs(dirArg)
			if err != nil {
				return usoErr("caminho inválido: %v", err)
			}
			if !formaDirPendenciasValida(dirAbs) {
				return usoErr("pasta fora da forma <projeto>/TG-<ref>[/<papel>/<rodada>]/pendencias (o daemon ignora o arquivo sem avisar): %s", dirAbs)
			}

			tmpPath := filepath.Join(dirAbs, "."+slug+".md.tmp")
			mdPath := filepath.Join(dirAbs, slug+".md")
			okPath := filepath.Join(dirAbs, slug+".registrada.json")
			errPath := filepath.Join(dirAbs, slug+".erro.txt")

			if existeCaminho(tmpPath) {
				if err := os.Rename(tmpPath, mdPath); err != nil {
					return usoErr("não consegui mover %s para %s: %v", tmpPath, mdPath, err)
				}
			} else if !existeCaminho(mdPath) {
				return usoErr("nem %s nem %s existem", tmpPath, mdPath)
			}

			tinhaErro := false
			erroIni := ""
			if existeCaminho(errPath) {
				tinhaErro = true
				if b, err := os.ReadFile(errPath); err == nil {
					erroIni = string(b)
				}
			}

			intervalo := time.Second
			if a.intervaloPendAbrir > 0 {
				intervalo = a.intervaloPendAbrir
			}
			limite := time.Duration(limiteS) * time.Second
			inicio := time.Now()
			ctx := cmd.Context()

			emitirRecusa := func(texto string) error {
				textoLimpo := strings.TrimRight(texto, "\r\n")
				if textoLimpo == "" {
					textoLimpo = "(erro ilegível)"
				}
				res := ResultadoPendAbrir{
					Estado:  "recusada",
					Arquivo: mdPath,
					Erro:    textoLimpo,
				}
				if err := a.emit(res, func(w io.Writer) error {
					if _, err := fmt.Fprintln(w, textoLimpo); err != nil {
						return err
					}
					_, err := fmt.Fprintf(w, "pendência recusada: %s\n", mdPath)
					return err
				}); err != nil {
					return err
				}
				return errCodigoSaida{code: 1}
			}

			for {
				if existeCaminho(okPath) {
					id, chave, url, ok := lerRegistradaJSON(okPath)
					if !ok {
						res := ResultadoPendAbrir{
							Estado:  "ilegivel",
							Arquivo: okPath,
							Erro:    fmt.Sprintf("pendência registrada, mas %s está ilegível: leia-o à mão", okPath),
						}
						if err := a.emit(res, func(w io.Writer) error {
							_, err := fmt.Fprintln(w, res.Erro)
							return err
						}); err != nil {
							return err
						}
						return errCodigoSaida{code: output.ExitUsage}
					}
					res := ResultadoPendAbrir{
						Estado:  "registrada",
						Arquivo: mdPath,
						ID:      id,
						Chave:   chave,
						URL:     url,
					}
					return a.emit(res, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "pendência registrada: id=%s chave=%s url=%s\n", id, chave, url)
						return err
					})
				}

				if existeCaminho(errPath) {
					erroAgora := ""
					if b, err := os.ReadFile(errPath); err == nil {
						erroAgora = string(b)
					}
					if !tinhaErro || erroAgora != erroIni {
						return emitirRecusa(erroAgora)
					}
				}

				if time.Since(inicio) >= limite {
					if existeCaminho(errPath) {
						erroAgora := ""
						if b, err := os.ReadFile(errPath); err == nil {
							erroAgora = string(b)
						}
						return emitirRecusa(erroAgora)
					}
					res := ResultadoPendAbrir{
						Estado:  "nao_registrada",
						Arquivo: mdPath,
					}
					if err := a.emit(res, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "pendência não registrada: %s\n", mdPath)
						return err
					}); err != nil {
						return err
					}
					return errCodigoSaida{code: 3}
				}

				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(intervalo):
				}
			}
		},
	}
	cmd.Flags().IntVar(&limiteS, "limite-s", 30, "espera máxima em segundos (0 a 7200)")
	return cmd
}

func parseInteiroLimite(raw string, minimo, maximo int) (int, error) {
	if raw == "" || len(raw) > 9 {
		return 0, fmt.Errorf("valor fora do intervalo")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, fmt.Errorf("não numérico")
		}
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minimo || v > maximo {
		return 0, fmt.Errorf("fora do intervalo")
	}
	return v, nil
}

func formaDirPendenciasValida(dirAbs string) bool {
	limpo := filepath.Clean(dirAbs)
	partes := strings.Split(limpo, string(filepath.Separator))
	n := len(partes)
	if n < 4 || partes[n-1] != "pendencias" {
		return false
	}
	// Forma coordenador: .../<projeto>/TG-<ref>/pendencias
	if partes[n-3] != "" && reTGPendAbrir.MatchString(partes[n-2]) {
		return true
	}
	// Forma worker: .../<projeto>/TG-<ref>/<papel>/<rodada>/pendencias
	if n >= 6 && partes[n-5] != "" && reTGPendAbrir.MatchString(partes[n-4]) && partes[n-3] != "" && partes[n-2] != "" {
		return true
	}
	return false
}

func existeCaminho(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func lerRegistradaJSON(p string) (id, chave, url string, ok bool) {
	b, err := os.ReadFile(p)
	if err != nil || len(strings.TrimSpace(string(b))) == 0 {
		return "", "", "", false
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil || obj == nil {
		return "", "", "", false
	}
	campo := func(k string) string {
		v, exists := obj[k]
		if !exists || v == nil {
			return "?"
		}
		switch t := v.(type) {
		case string:
			if t == "" {
				return "?"
			}
			return t
		case float64:
			if t == float64(int64(t)) {
				return strconv.FormatInt(int64(t), 10)
			}
			return strconv.FormatFloat(t, 'f', -1, 64)
		default:
			return fmt.Sprint(t)
		}
	}
	return campo("id"), campo("chave"), campo("url"), true
}
