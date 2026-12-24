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
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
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

	rawAntes, err := os.ReadFile(req.Arquivo)
	if err != nil {
		return ResultadoValidacaoRelatorio{}, err
	}
	hAntes := sha256.Sum256(rawAntes)
	hashAntes := hex.EncodeToString(hAntes[:])

	// S2: captura única congelada em arquivo temporário imutável para que o validador externo
	// inspecione exatamente os mesmos bytes de rawAntes (imune a troca/restauração concorrente).
	tmpArq, errTmp := os.CreateTemp("", "orq-rel-captura-*.md")
	if errTmp != nil {
		return ResultadoValidacaoRelatorio{}, errTmp
	}
	tmpPath := tmpArq.Name()
	if _, errW := tmpArq.Write(rawAntes); errW != nil {
		_ = tmpArq.Close()
		return ResultadoValidacaoRelatorio{}, errW
	}
	if errC := tmpArq.Close(); errC != nil {
		return ResultadoValidacaoRelatorio{}, errC
	}
	_ = os.Chmod(tmpPath, 0o400)
	defer func() {
		_ = os.Chmod(tmpPath, 0o600)
		_ = os.Remove(tmpPath)
	}()

	if strings.TrimSpace(v.Script) == "" || !filepath.IsAbs(v.Script) {
		return ResultadoValidacaoRelatorio{}, errors.New("script validar-relatorio.py requer caminho absoluto confiável")
	}
	py := v.PythonBin
	if py == "" {
		py = "/usr/bin/python3"
	}
	args := []string{v.Script, "--arquivo", tmpPath}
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

	// Confere integridade tanto do arquivo original quanto da cópia congelada após a validação.
	rawDepois, err := os.ReadFile(req.Arquivo)
	if err != nil {
		return ResultadoValidacaoRelatorio{}, err
	}
	rawTmpDepois, errTmpDepois := os.ReadFile(tmpPath)
	if errTmpDepois != nil {
		return ResultadoValidacaoRelatorio{}, errTmpDepois
	}
	hDepois := sha256.Sum256(rawDepois)
	hashDepois := hex.EncodeToString(hDepois[:])
	if hashAntes != hashDepois || !bytes.Equal(rawAntes, rawDepois) || !bytes.Equal(rawAntes, rawTmpDepois) {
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
	if res.Valido && req.Rodada > 0 {
		if mRod := reRodadaRel.FindStringSubmatch(string(rawAntes)); len(mRod) >= 2 {
			if rodBytes, errR := strconv.Atoi(mRod[1]); errR == nil && rodBytes != req.Rodada {
				res.Valido = false
				res.Motivo = "rodada_divergente_na_captura_imutavel"
			}
		}
	}
	if res.Valido && req.SHAEsperado != "" {
		if !ehSHA40Hex(res.SHAEncontrado) || !strings.EqualFold(res.SHAEncontrado, req.SHAEsperado) ||
			!strings.Contains(strings.ToLower(string(rawAntes)), strings.ToLower(req.SHAEsperado)) {
			res.Valido = false
			res.Motivo = "sha_encontrado_nao_integral_ou_divergente"
		}
	}
	if res.Valido && strings.TrimSpace(res.PRURL) == "" {
		if prExtraida := extrairPRURLRelatorio(string(rawAntes), req.PREsperada); prExtraida != "" {
			res.PRURL = prExtraida
		}
	}
	if res.Valido && req.Papel == "revisao" {
		// S2: extrai veredito canônico compartilhado com a Store e contagens a partir da captura imutável
		// já validada (rawAntes == rawDepois == rawTmpDepois, sem releitura posterior).
		ver, bloq, ser, men, invalidoOuAmbiguo := extrairVereditoEAchadosRelatorio(string(rawAntes))
		if invalidoOuAmbiguo {
			res.Valido = false
			res.Motivo = "revisao_veredito_invalido_ou_ambiguo"
		} else {
			if strings.TrimSpace(res.Veredito) == "" && ver != "" {
				res.Veredito = ver
			} else if strings.TrimSpace(res.Veredito) != "" {
				if norm, ok := central.NormalizarVereditoRevisao(res.Veredito); ok {
					res.Veredito = norm
				} else {
					res.Valido = false
					res.Motivo = "revisao_veredito_invalido"
				}
			}
			if res.AchadosBloqueantes == nil && bloq != nil {
				res.AchadosBloqueantes = bloq
			}
			if res.AchadosSerios == nil && ser != nil {
				res.AchadosSerios = ser
			}
			if res.AchadosMenores == nil && men != nil {
				res.AchadosMenores = men
			}
		}
		if res.Valido {
			verCanon, ok := central.NormalizarVereditoRevisao(res.Veredito)
			if !ok || res.AchadosBloqueantes == nil || res.AchadosSerios == nil {
				res.Valido = false
				res.Motivo = "revisao_sem_veredito_ou_contagens"
			} else if verCanon == "aprovada" && (*res.AchadosBloqueantes > 0 || *res.AchadosSerios > 0) {
				res.Valido = false
				res.Motivo = "revisao_aprovada_contradiz_achados_impeditivos"
			}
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
// Quando HerdrBin está preenchido (ou disponível) e `herdr-workers.sh filhos` retorna `sem_filhos`,
// corrobora a árvore real por PID (`herdr pane process-info` + `ps`) para detectar processos ativos
// sem shell intermediário (ex.: `agy -> go -> compile`, S1).
type AdaptadorHerdrScript struct {
	Script   string
	HerdrBin string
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
		// S1: herdr-workers.sh filhos filtra apenas shells (bash/zsh/sh/dash/fish).
		// Corrobora processos descendentes ativos sem shell (ex.: agy -> go -> compile) via PID real.
		if res.PaneID != "" {
			statusProc, qtdProc, chamadasExtra, errProc := corroborarProcessosNaoShell(ctx, a.HerdrBin, res.PaneID)
			res.ChamadasHerdr += chamadasExtra
			if errProc != nil {
				// S1: falha na consulta complementar NUNCA pode autorizar classificação `sem_filhos`/`worker_parado`.
				res.Status = "erro"
				return res, errProc
			}
			switch statusProc {
			case "com_filhos":
				res.Status = "com_filhos"
				res.QtdFilhos = qtdProc
				res.IncluiNaoShel = true
				return res, nil
			case "raizes_ausentes":
				res.Status = "raizes_ausentes"
				return res, nil
			case "sem_filhos":
				res.Status = "sem_filhos"
				return res, nil
			}
		}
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

var (
	// S2: aceita texto simples e Markdown com `:` antes ou depois de `**`/`__`/`*` e captura chave e valor completo.
	reVereditoRel = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:(?:\*\*|__|\*)?\s*(veredito|resultado)\s*(?:\*\*|__|\*)?\s*[:—-]|(?:\*\*|__|\*)\s*(veredito|resultado)\s*[:—-]\s*(?:\*\*|__|\*))\s*(.+?)\s*$`)
	reAchadosRel  = regexp.MustCompile(`(?i)bloqueante\s*=\s*(\d+)\s*[,; ]+\s*serio\s*=\s*(\d+)(?:\s*[,; ]+\s*menor\s*=\s*(\d+))?`)
	reRodadaRel   = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:\*\*)?rodada(?:\*\*)?\s*[:—-]\s*(\d+)\b`)
	rePRURLRel    = regexp.MustCompile(`https?://[^\s|)>]+/(?:pull|merge_requests)/\d+`)
)

func extrairPRURLRelatorio(conteudo, prEsperada string) string {
	urls := rePRURLRel.FindAllString(conteudo, -1)
	if len(urls) == 0 {
		return ""
	}
	if prEsperada != "" {
		for _, u := range urls {
			if strings.EqualFold(strings.TrimSpace(u), strings.TrimSpace(prEsperada)) {
				return strings.TrimSpace(u)
			}
		}
	}
	return strings.TrimSpace(urls[0])
}

func extrairVereditoEAchadosRelatorio(conteudo string) (veredito string, bloq, ser, men *int, invalidoOuAmbiguo bool) {
	var vereditoValido string
	var temLinha bool
	for _, m := range reVereditoRel.FindAllStringSubmatch(conteudo, -1) {
		if len(m) < 4 {
			continue
		}
		chave := strings.ToLower(strings.TrimSpace(m[1]))
		if chave == "" {
			chave = strings.ToLower(strings.TrimSpace(m[2]))
		}
		valor := m[3]
		temLinha = true
		norm, ok := central.NormalizarVereditoRevisao(valor)
		if !ok {
			// S2: qualquer linha explícita "Veredito:" com valor truncado/inválido (ex.: "Veredito: com")
			// invalida a extração mesmo se existir outra linha "Resultado: aprovada".
			if chave == "veredito" {
				invalidoOuAmbiguo = true
			}
			continue
		}
		if vereditoValido == "" {
			vereditoValido = norm
		} else if vereditoValido != norm {
			ehAprov1 := vereditoValido == "aprovada"
			ehAprov2 := norm == "aprovada"
			if ehAprov1 != ehAprov2 {
				invalidoOuAmbiguo = true
			}
		}
	}
	if temLinha && !invalidoOuAmbiguo {
		veredito = vereditoValido
	}
	if m := reAchadosRel.FindStringSubmatch(conteudo); len(m) >= 3 {
		if b, err := strconv.Atoi(m[1]); err == nil {
			bloq = &b
		}
		if s, err := strconv.Atoi(m[2]); err == nil {
			ser = &s
		}
		if len(m) >= 4 && m[3] != "" {
			if mn, err := strconv.Atoi(m[3]); err == nil {
				men = &mn
			}
		}
	}
	return veredito, bloq, ser, men, invalidoOuAmbiguo
}

// corroborarProcessosNaoShell consulta `herdr pane process-info --pane <pane>` + `ps -eo pid=,ppid=,comm=`
// conforme o contrato real do Herdr (herdr-workers.sh:310) para detectar processos ativos descendentes
// das raízes do pane que não rodam sob shell (S1: ex. `agy -> go -> compile`).
// Qualquer erro na consulta complementar retorna erro explícito para preservar `estado_desconhecido`.
func corroborarProcessosNaoShell(ctx context.Context, herdrBin, paneID string) (status string, qtd int, chamadasHerdr int64, err error) {
	if herdrBin == "" {
		herdrBin, err = exec.LookPath("herdr")
		if err != nil {
			return "", 0, 0, nil
		}
	}
	outInfo, errCmd := exec.CommandContext(ctx, herdrBin, "pane", "process-info", "--pane", paneID).Output()
	chamadasHerdr = 1
	if errCmd != nil {
		return "erro", 0, chamadasHerdr, fmt.Errorf("herdr pane process-info --pane %s falhou: %w", paneID, errCmd)
	}
	var pi struct {
		Result struct {
			ProcessInfo struct {
				ForegroundProcesses []struct {
					PID int `json:"pid"`
				} `json:"foreground_processes"`
				Process struct {
					PID int `json:"pid"`
				} `json:"process"`
				PID int `json:"pid"`
			} `json:"process_info"`
			ForegroundProcesses []struct {
				PID int `json:"pid"`
			} `json:"foreground_processes"`
			Process struct {
				PID int `json:"pid"`
			} `json:"process"`
		} `json:"result"`
	}
	if errJ := json.Unmarshal(outInfo, &pi); errJ != nil {
		return "erro", 0, chamadasHerdr, fmt.Errorf("JSON inválido de herdr pane process-info: %w", errJ)
	}
	raizes := map[int]bool{}
	for _, p := range pi.Result.ProcessInfo.ForegroundProcesses {
		if p.PID > 0 {
			raizes[p.PID] = true
		}
	}
	if pi.Result.ProcessInfo.Process.PID > 0 {
		raizes[pi.Result.ProcessInfo.Process.PID] = true
	}
	if pi.Result.ProcessInfo.PID > 0 {
		raizes[pi.Result.ProcessInfo.PID] = true
	}
	for _, p := range pi.Result.ForegroundProcesses {
		if p.PID > 0 {
			raizes[p.PID] = true
		}
	}
	if pi.Result.Process.PID > 0 {
		raizes[pi.Result.Process.PID] = true
	}
	if len(raizes) == 0 {
		return "raizes_ausentes", 0, chamadasHerdr, nil
	}
	outPS, errPS := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,comm=").Output()
	if errPS != nil {
		return "erro", 0, chamadasHerdr, fmt.Errorf("ps falhou na corroboração de processos: %w", errPS)
	}
	return classificarArvorePS(raizes, string(outPS)), countDescendentesAtivos(raizes, string(outPS)), chamadasHerdr, nil
}

// classificarArvorePS e countDescendentesAtivos analisam a saída de `ps -eo pid=,ppid=,comm=`
// por PID/PPID (nunca pgrep -f), exigindo que ao menos uma raiz informada pelo Herdr esteja
// presente na amostra de `ps` (S1: raiz ausente em `ps` retorna `raizes_ausentes`, nunca `sem_filhos`),
// e classificando descendentes sem descartar `node`/`python` apenas pelo nome (S1).
func classificarArvorePS(raizes map[int]bool, psOut string) string {
	if len(raizes) == 0 {
		return "raizes_ausentes"
	}
	raizesEncontradas, ativos := analisarArvorePS(raizes, psOut)
	if !raizesEncontradas {
		return "raizes_ausentes"
	}
	if ativos > 0 {
		return "com_filhos"
	}
	return "sem_filhos"
}

func countDescendentesAtivos(raizes map[int]bool, psOut string) int {
	_, ativos := analisarArvorePS(raizes, psOut)
	return ativos
}

func analisarArvorePS(raizes map[int]bool, psOut string) (raizesEncontradas bool, ativos int) {
	type proc struct {
		pid, ppid int
		comm      string
	}
	filhosDe := map[int][]proc{}
	pidsPresentes := map[int]bool{}
	for _, line := range strings.Split(psOut, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		pidsPresentes[pid] = true
		filhosDe[ppid] = append(filhosDe[ppid], proc{pid: pid, ppid: ppid, comm: strings.ToLower(f[2])})
	}
	visitados := map[int]bool{}
	fila := make([]int, 0, len(raizes))
	for r := range raizes {
		if pidsPresentes[r] {
			raizesEncontradas = true
			visitados[r] = true
			fila = append(fila, r)
		}
	}
	if !raizesEncontradas {
		return false, 0
	}
	for len(fila) > 0 {
		cur := fila[0]
		fila = fila[1:]
		for _, ch := range filhosDe[cur] {
			if visitados[ch.pid] {
				continue
			}
			visitados[ch.pid] = true
			fila = append(fila, ch.pid)
			// S1: não descartar processos como `node` ou `python` pelo nome (ferramentas de build/testes
			// do frontend/backend rodam sob eles); qualquer filho direto sob o pane conta como ativo.
			ativos++
		}
	}
	return true, ativos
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
