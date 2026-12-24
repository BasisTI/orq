// Package acompanhamento implementa o acompanhamento orientado a eventos da onda e das US
// (US #149): adaptadores passivos somente leitura, produtor local por tentativa (daemon) e
// consumidor com cursor persistente, entrega repetível e confirmação explícita de prefixo.
//
// Regra de ouro: observação estritamente passiva. Nenhum adaptador ou produtor deste pacote
// envia teclas (Enter), prompts, aprovações, consumo de avisos ou liberações de reserva.
package acompanhamento

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ResultadoValidacaoRelatorio resume a validação passiva e atômica de um relatório local.
type ResultadoValidacaoRelatorio struct {
	Existe             bool   `json:"existe"`
	Valido             bool   `json:"valido"`
	Motivo             string `json:"motivo,omitempty"`
	SHA256             string `json:"sha256,omitempty"`
	SHAEncontrado      string `json:"sha_encontrado,omitempty"`
	RodadaEncontrada   int    `json:"rodada_encontrada,omitempty"`
	PRURL              string `json:"pr_url,omitempty"`
	Veredito           string `json:"veredito,omitempty"`
	AchadosBloqueantes *int   `json:"achados_bloqueantes,omitempty"`
	AchadosSerios      *int   `json:"achados_serios,omitempty"`
	AchadosMenores     *int   `json:"achados_menores,omitempty"`
}

// PedidoValidacaoRelatorio define os critérios estritos de validação de um relatório.
type PedidoValidacaoRelatorio struct {
	Arquivo     string
	SHAEsperado string // integral de 40 hex quando informado (prefixo curto é recusado)
	Rodada      int
	Papel       string // planejamento | implementacao | revisao
	InicioEpoch int64
	PREsperada  string
}

// ValidadorRelatorio valida relatórios locais sem mutá-los.
type ValidadorRelatorio interface {
	Validar(ctx context.Context, req PedidoValidacaoRelatorio) (ResultadoValidacaoRelatorio, error)
}

// LeituraEstadoAgente representa o resultado de uma consulta passiva de estado do agente no Herdr.
type LeituraEstadoAgente struct {
	Estado        string // working | idle | blocked | done | sumiu | desconhecido | erro
	PaneID        string
	SessaoID      string
	ChamadasHerdr int64
}

// LeituraFilhosAgente representa o resultado da inspeção da árvore de processos do pane.
type LeituraFilhosAgente struct {
	// Status: "com_filhos", "sem_filhos", "raizes_ausentes", "sumiu", "erro"
	Status        string
	QtdFilhos     int
	IncluiNaoShel bool
	PaneID        string
	ChamadasHerdr int64
}

// ObservadorHerdr encapsula leituras passivas do Herdr (nunca envia teclas nem prompts).
type ObservadorHerdr interface {
	Estado(ctx context.Context, agente string) (LeituraEstadoAgente, error)
	Filhos(ctx context.Context, agente string) (LeituraFilhosAgente, error)
}

// ClassificadorAgyPassivo classifica diálogos de permissão do agy sem enviar teclas nem gravar logs.
type ClassificadorAgyPassivo interface {
	Classificar(ctx context.Context, comando string) (string, error) // aprova_candidato | decisao | desconhecido
}

// ValidadorScriptRelatorio invoca validar-relatorio.py por caminho absoluto confiável,
// garantindo arquivo regular não temporário, hash SHA-256 estável antes e depois da validação
// e SHA integral de 40 caracteres hexadecimais (nunca aceita prefixo curto).
type ValidadorScriptRelatorio struct {
	PythonBin string
	Script    string
}

func (v ValidadorScriptRelatorio) Validar(ctx context.Context, req PedidoValidacaoRelatorio) (ResultadoValidacaoRelatorio, error) {
	if strings.TrimSpace(req.Arquivo) == "" {
		return ResultadoValidacaoRelatorio{Existe: false, Valido: false, Motivo: "caminho_vazio"}, nil
	}
	base := filepath.Base(req.Arquivo)
	if strings.HasPrefix(base, ".") || strings.HasSuffix(base, ".tmp") {
		return ResultadoValidacaoRelatorio{Existe: false, Valido: false, Motivo: "arquivo_temporario_ignorado"}, nil
	}
	info, err := os.Stat(req.Arquivo)
	if errors.Is(err, os.ErrNotExist) {
		return ResultadoValidacaoRelatorio{Existe: false, Valido: false, Motivo: "ausente"}, nil
	}
	if err != nil {
		return ResultadoValidacaoRelatorio{}, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return ResultadoValidacaoRelatorio{Existe: false, Valido: false, Motivo: "vazio_ou_nao_regular"}, nil
	}
	if req.SHAEsperado != "" && !ehSHA40Hex(req.SHAEsperado) {
		return ResultadoValidacaoRelatorio{Existe: true, Valido: false, Motivo: "sha_esperado_nao_integral"}, nil
	}

	hashAntes, err := hashArquivoSHA256(req.Arquivo)
	if err != nil {
		return ResultadoValidacaoRelatorio{}, err
	}

	if strings.TrimSpace(v.Script) == "" || !filepath.IsAbs(v.Script) {
		return ResultadoValidacaoRelatorio{}, errors.New("script validar-relatorio.py requer caminho absoluto confiável")
	}
	py := v.PythonBin
	if py == "" {
		py = "/usr/bin/python3"
	}
	args := []string{v.Script, "--arquivo", req.Arquivo}
	if req.SHAEsperado != "" {
		args = append(args, "--sha", req.SHAEsperado)
	}
	if req.Rodada > 0 {
		args = append(args, "--rodada", strconv.Itoa(req.Rodada))
	}
	if req.InicioEpoch > 0 {
		args = append(args, "--inicio-epoch", strconv.FormatInt(req.InicioEpoch, 10))
	}
	if req.PREsperada != "" {
		args = append(args, "--pr", req.PREsperada)
	}

	cmd := exec.CommandContext(ctx, py, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()

	hashDepois, err := hashArquivoSHA256(req.Arquivo)
	if err != nil {
		return ResultadoValidacaoRelatorio{}, err
	}
	if hashAntes != hashDepois {
		return ResultadoValidacaoRelatorio{
			Existe: true,
			Valido: false,
			Motivo: "hash_alterado_durante_validacao",
			SHA256: hashDepois,
		}, nil
	}

	var parsed struct {
		Valido             bool   `json:"valido"`
		Motivo             string `json:"motivo"`
		SHAEncontrado      string `json:"sha_encontrado"`
		RodadaEncontrada   int    `json:"rodada_encontrada"`
		PREncontrada       string `json:"pr_encontrada"`
		Veredito           string `json:"veredito"`
		AchadosBloqueantes *int   `json:"achados_bloqueantes"`
		AchadosSerios      *int   `json:"achados_serios"`
		AchadosMenores     *int   `json:"achados_menores"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parsed)
	res := ResultadoValidacaoRelatorio{
		Existe:             true,
		Valido:             runErr == nil && parsed.Valido,
		Motivo:             parsed.Motivo,
		SHA256:             hashDepois,
		SHAEncontrado:      strings.ToLower(strings.TrimSpace(parsed.SHAEncontrado)),
		RodadaEncontrada:   parsed.RodadaEncontrada,
		PRURL:              parsed.PREncontrada,
		Veredito:           parsed.Veredito,
		AchadosBloqueantes: parsed.AchadosBloqueantes,
		AchadosSerios:      parsed.AchadosSerios,
		AchadosMenores:     parsed.AchadosMenores,
	}
	if res.Valido && req.SHAEsperado != "" {
		if !ehSHA40Hex(res.SHAEncontrado) || !strings.EqualFold(res.SHAEncontrado, req.SHAEsperado) {
			res.Valido = false
			res.Motivo = "sha_encontrado_nao_integral_ou_divergente"
		}
	}
	if res.Valido && req.Papel == "revisao" {
		if strings.TrimSpace(res.Veredito) == "" || res.AchadosBloqueantes == nil || res.AchadosSerios == nil {
			res.Valido = false
			res.Motivo = "revisao_sem_veredito_ou_contagens"
		}
	}
	if !res.Valido && res.Motivo == "" {
		res.Motivo = "invalido"
	}
	return res, nil
}

// AdaptadorHerdrScript invoca herdr-workers.sh exclusivamente em modo leitura (`estado` e `filhos`).
// Contabiliza chamadas reais: `estado` = 1 chamada Herdr (`agent get`); `filhos` bem-sucedido =
// 2 chamadas Herdr (`agent get` + `pane process-info`), conforme instrumento do parecer.
type AdaptadorHerdrScript struct {
	Script string
}

func (a AdaptadorHerdrScript) Estado(ctx context.Context, agente string) (LeituraEstadoAgente, error) {
	if !filepath.IsAbs(a.Script) {
		return LeituraEstadoAgente{Estado: "erro"}, errors.New("herdr-workers.sh requer caminho absoluto confiável")
	}
	cmd := exec.CommandContext(ctx, a.Script, "estado", agente)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	res := LeituraEstadoAgente{ChamadasHerdr: 1}
	var parsed struct {
		Sinal  string `json:"sinal"`
		Estado string `json:"estado"`
		Pane   string `json:"pane"`
		Sessao string `json:"sessao"`
	}
	if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parsed) == nil {
		res.PaneID = parsed.Pane
		res.SessaoID = parsed.Sessao
		if parsed.Estado != "" {
			res.Estado = parsed.Estado
		} else if parsed.Sinal != "" {
			res.Estado = parsed.Sinal
		}
	}
	if res.Estado == "" {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			switch exitErr.ExitCode() {
			case 0:
				res.Estado = "working"
			case 10:
				res.Estado = "idle"
			case 11:
				res.Estado = "blocked"
			case 12:
				res.Estado = "done"
			case 13:
				res.Estado = "sumiu"
			case 14:
				res.Estado = "desconhecido"
			default:
				res.Estado = "erro"
			}
		} else if err != nil {
			res.Estado = "erro"
		}
	}
	if res.Estado == "erro" {
		return res, fmt.Errorf("falha ao consultar estado de %s no Herdr", agente)
	}
	return res, nil
}

func (a AdaptadorHerdrScript) Filhos(ctx context.Context, agente string) (LeituraFilhosAgente, error) {
	if !filepath.IsAbs(a.Script) {
		return LeituraFilhosAgente{Status: "erro"}, errors.New("herdr-workers.sh requer caminho absoluto confiável")
	}
	cmd := exec.CommandContext(ctx, a.Script, "filhos", agente)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	// Um `filhos` bem-sucedido chama `agent get` e `pane process-info` = 2 chamadas Herdr.
	res := LeituraFilhosAgente{ChamadasHerdr: 2}
	var parsed struct {
		Sinal  string `json:"sinal"`
		Pane   string `json:"pane"`
		Filhos []struct {
			PID  int    `json:"pid"`
			Nome string `json:"nome"`
		} `json:"filhos"`
		Raizes []int `json:"raizes"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parsed)
	res.PaneID = parsed.Pane
	res.QtdFilhos = len(parsed.Filhos)

	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			res.Status = "erro"
			res.ChamadasHerdr = 1
			return res, err
		}
	}
	switch code {
	case 10:
		res.Status = "com_filhos"
		return res, nil
	case 0:
		res.Status = "sem_filhos"
		return res, nil
	case 13:
		res.Status = "sumiu"
		res.ChamadasHerdr = 1
		return res, nil
	default:
		res.Status = "erro"
		return res, fmt.Errorf("herdr-workers.sh filhos retornou código %d", code)
	}
}

// AdaptadorVigiaAgyPassivo invoca `vigia-agy.sh --classificar <cmd>` exclusivamente em modo
// classificação pura (nunca envia Enter nem toca no pane nem grava TSV).
type AdaptadorVigiaAgyPassivo struct {
	Script    string
	OpcoesArg []string
}

func (a AdaptadorVigiaAgyPassivo) Classificar(ctx context.Context, comando string) (string, error) {
	if !filepath.IsAbs(a.Script) {
		return "desconhecido", errors.New("vigia-agy.sh requer caminho absoluto confiável")
	}
	args := append([]string{"--classificar", comando}, a.OpcoesArg...)
	cmd := exec.CommandContext(ctx, a.Script, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	txt := strings.TrimSpace(out.String())
	if err == nil && txt == "aprova" {
		return "aprova_candidato", nil
	}
	if strings.HasPrefix(txt, "para:") {
		return "decisao", nil
	}
	return "desconhecido", err
}

func hashArquivoSHA256(caminho string) (string, error) {
	b, err := os.ReadFile(caminho)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func ehSHA40Hex(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// ContadoresChamadas acumula custos reais de observação para registro em acompanhamento_metrica.
type ContadoresChamadas struct {
	ForjaGitHub int64
	ForjaGitLab int64
	Herdr       int64
	CacheEmDia  int64
}

// AgoraUTC retorna o instante atual formatado em RFC3339 UTC.
func AgoraUTC(now func() time.Time) time.Time {
	if now != nil {
		return now().UTC()
	}
	return time.Now().UTC()
}
