package upgrade

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Canais explícitos de atualização do orq (A7: nunca inferir plugin pela presença do herdr).
const (
	CanalRelease = "release"
	CanalPlugin  = "plugin"
	CanalGo      = "go"
)

// ValidarCanal confere se o canal explícito informado é válido.
func ValidarCanal(canal string) error {
	switch strings.TrimSpace(canal) {
	case "", CanalRelease, CanalPlugin, CanalGo:
		return nil
	default:
		return fmt.Errorf("canal de atualização %q inválido: use release, plugin ou go", canal)
	}
}

// OpcoesRelease configura o download e validação de um artefato de GitHub Release.
type OpcoesRelease struct {
	BaseURL string // ex.: https://github.com/BasisTI/orq/releases/download/v2026.12.25.1
	Versao  string // ex.: v2026.12.25.1
	OS      string // padrão: runtime.GOOS
	Arch    string // padrão: runtime.GOARCH (amd64 | arm64)
	Cliente *http.Client
}

// ResolverUltimaTagRelease consulta a API de releases (/repos/<repo>/releases/latest) e devolve
// a última tag publicada iniciada por "v" (S13: nunca montar releases/download/main).
func ResolverUltimaTagRelease(ctx context.Context, apiBaseURL, repo string, cli *http.Client) (string, error) {
	if strings.TrimSpace(apiBaseURL) == "" {
		apiBaseURL = "https://api.github.com"
	}
	if strings.TrimSpace(repo) == "" {
		repo = RepoPlugin
	}
	if cli == nil {
		cli = http.DefaultClient
	}
	url := strings.TrimRight(apiBaseURL, "/") + "/repos/" + strings.Trim(repo, "/") + "/releases/latest"
	body, err := baixarTexto(ctx, cli, url)
	if err != nil {
		return "", fmt.Errorf("consultar última release em %s: %w", url, err)
	}
	var resp struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		return "", fmt.Errorf("resposta inválida de %s: %w", url, err)
	}
	tag := strings.TrimSpace(resp.TagName)
	if tag == "" || !strings.HasPrefix(tag, "v") {
		return "", fmt.Errorf("tag de release inválida %q (esperado prefixo v*)", tag)
	}
	return tag, nil
}

// ValidarPlataformaRelease garante que o alvo é suportado pelas releases (linux/amd64 ou linux/arm64).
func ValidarPlataformaRelease(goos, goarch string) error {
	if goos != "linux" {
		return fmt.Errorf("sistema %q não suportado por GitHub Releases (suportado: linux)", goos)
	}
	if goarch != "amd64" && goarch != "arm64" {
		return fmt.Errorf("arquitetura %q não suportada por GitHub Releases (suportadas: amd64, arm64)", goarch)
	}
	return nil
}

// NomeArtefatoRelease devolve o nome padronizado do binário na release.
func NomeArtefatoRelease(versao, goos, goarch string) string {
	return fmt.Sprintf("orq_%s_%s_%s", versao, goos, goarch)
}

// ValidarChecksumSHA256 confere o hash SHA-256 de um arquivo contra o conteúdo de SHA256SUMS.
func ValidarChecksumSHA256(arquivo, nomeArtefato, conteudoSums string) error {
	esperado := ""
	sc := bufio.NewScanner(strings.NewReader(conteudoSums))
	for sc.Scan() {
		campos := strings.Fields(sc.Text())
		if len(campos) >= 2 && strings.TrimPrefix(campos[1], "*") == nomeArtefato {
			esperado = strings.ToLower(campos[0])
			break
		}
	}
	if esperado == "" {
		return fmt.Errorf("checksum de %s não encontrado em SHA256SUMS", nomeArtefato)
	}
	f, err := os.Open(arquivo)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	atual := hex.EncodeToString(h.Sum(nil))
	if atual != esperado {
		return fmt.Errorf("checksum SHA-256 divergente para %s: esperado %s, obtido %s", nomeArtefato, esperado, atual)
	}
	return nil
}

// BaixarEValidarRelease baixa o artefato e SHA256SUMS da release para um diretório temporário,
// valida arquitetura, versão e checksum SHA-256 e devolve o caminho do binário validado.
func BaixarEValidarRelease(ctx context.Context, op OpcoesRelease, dirTemp string) (string, error) {
	goos := op.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := op.Arch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if err := ValidarPlataformaRelease(goos, goarch); err != nil {
		return "", err
	}
	if strings.TrimSpace(op.Versao) == "" || strings.TrimSpace(op.BaseURL) == "" {
		return "", errors.New("versão e URL base da release são obrigatórios")
	}
	cli := op.Cliente
	if cli == nil {
		cli = http.DefaultClient
	}
	asset := NomeArtefatoRelease(op.Versao, goos, goarch)
	base := strings.TrimRight(op.BaseURL, "/")

	sums, err := baixarTexto(ctx, cli, base+"/SHA256SUMS")
	if err != nil {
		return "", fmt.Errorf("baixar SHA256SUMS: %w", err)
	}
	dst := filepath.Join(dirTemp, asset)
	if err := baixarArquivo(ctx, cli, base+"/"+asset, dst); err != nil {
		return "", fmt.Errorf("baixar %s: %w", asset, err)
	}
	if err := ValidarChecksumSHA256(dst, asset, sums); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return dst, nil
}

// TrocarBinarioAtomico substitui destino por novoBin de forma atômica, conservando o binário
// anterior em <destino>.prev até que verificarSaude(destino) retorne nil. Em caso de falha
// na prova de saúde ou compatibilidade, reverte automaticamente para o binário anterior (A7 / CA1).
func TrocarBinarioAtomico(destino, novoBin string, verificarSaude func(bin string) error) error {
	if err := os.MkdirAll(filepath.Dir(destino), 0o755); err != nil {
		return err
	}
	staging := destino + ".new"
	backup := destino + ".prev"

	// Copia novoBin para o mesmo filesystem de destino para garantir rename atômico.
	if err := copiarBinarioAtomico(novoBin, staging); err != nil {
		return err
	}

	temAnterior := false
	if _, err := os.Stat(destino); err == nil {
		temAnterior = true
		if err := copiarBinarioAtomico(destino, backup); err != nil {
			_ = os.Remove(staging)
			return fmt.Errorf("salvar backup do binário anterior: %w", err)
		}
	}

	if err := os.Rename(staging, destino); err != nil {
		_ = os.Remove(staging)
		if temAnterior {
			_ = os.Remove(backup)
		}
		return err
	}

	if verificarSaude != nil {
		if err := verificarSaude(destino); err != nil {
			// Reversão automática para o binário anterior preservado.
			if temAnterior {
				if rerr := os.Rename(backup, destino); rerr != nil {
					return fmt.Errorf("prova de saúde falhou (%w) e reversão para %s também falhou: %v", err, backup, rerr)
				}
			} else {
				_ = os.Remove(destino)
			}
			return fmt.Errorf("prova de saúde após troca falhou (binário anterior restaurado): %w", err)
		}
	}
	if temAnterior {
		_ = os.Remove(backup)
	}
	return nil
}

func copiarBinarioAtomico(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func baixarTexto(ctx context.Context, cli *http.Client, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d ao baixar %s", resp.StatusCode, u)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return string(b), err
}

func baixarArquivo(ctx context.Context, cli *http.Client, u, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d ao baixar %s", resp.StatusCode, u)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		_ = os.Remove(dst)
		return err
	}
	return f.Close()
}
