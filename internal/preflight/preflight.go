// Package preflight implementa o pré-voo estritamente somente leitura do despacho (US #147).
// Não muta banco, Herdr, Git, credenciais nem arquivos locais, não vaza segredos e bloqueia
// exclusivamente a operação afetada por cada divergência.
package preflight

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
)

// VersaoPreflight é a versão do esquema JSON devolvido por orq despacho preflight.
const VersaoPreflight = 1

// MinHerdrVersion é a versão mínima suportada do Herdr (alinhada ao herdr-plugin.toml).
const MinHerdrVersion = "0.9.3"

// Estados padronizados de cada operação no relatório de pré-voo (iguais em texto e JSON).
const (
	EstadoLiberada      = "liberada"
	EstadoBloqueada     = "bloqueada"
	EstadoNaoVerificada = "nao_verificada"
	EstadoNaoAplicavel  = "nao_aplicavel"
)

// Operações reconhecidas pelo pré-voo (vocabulário fechado).
const (
	OpConsultaCentral  = "consulta_central"
	OpContextoCompacto = "contexto_compacto"
	OpReserva          = "reserva_capacidade"
	OpPreCriacaoWorker = "pre_criacao_worker"
	OpEnvioWorker      = "envio_worker"
	OpForjaGitLab      = "forja_gitlab"
	OpForjaGitHub      = "forja_github"
	OpTaiga            = "taiga"
	OpCacheAutomatico  = "cache_automatico"
)

// OperacoesConhecidas lista todas as operações em ordem determinística.
var OperacoesConhecidas = []string{
	OpConsultaCentral,
	OpContextoCompacto,
	OpReserva,
	OpPreCriacaoWorker,
	OpEnvioWorker,
	OpForjaGitLab,
	OpForjaGitHub,
	OpTaiga,
	OpCacheAutomatico,
}

// EhOperacaoValida informa se op pertence ao catálogo fechado de operações do pré-voo.
func EhOperacaoValida(op string) bool {
	for _, c := range OperacoesConhecidas {
		if c == op {
			return true
		}
	}
	return false
}

// VersaoLocal descreve a versão da CLI em execução.
type VersaoLocal struct {
	Versao string `json:"versao"`
	Commit string `json:"commit,omitempty"`
	API    int    `json:"api"`
	APIMin int    `json:"api_min"`
}

// Opcoes configura uma execução somente leitura do pré-voo.
type Opcoes struct {
	Env             func(string) string
	EnvProcesso     func(string) string
	ArquivoEnv      map[string]string
	Ferramentas     enriquecer.Ferramentas
	VersaoCLI       VersaoLocal
	ProcRaiz        string
	ConfirmarDaemon func(dir, pid string) error
	ConsultarBin    func(ctx context.Context, caminho string) (upgrade.Info, error)
	TransporteHTTP  http.RoundTripper
	Now             func() time.Time

	// Parâmetros do alvo de despacho (todos opcionais).
	OperacaoAlvo    string
	OndaID          int64
	CoordNome       string
	ContratoPath    string
	ContratoDados   []byte // alternativa em memória para testes
	RepoDir         string
	WorktreeDir     string
	BranchBase      string
	PaneAlvo        string
	WorkspaceAlvo   string
	AgenteAlvo      string
	ModeloObs       string
	EsforcoObs      string
	HarnessObs      string
	FamiliaObs      string
	OrigemEvidencia string
	TTLInformado    bool
	TTL             time.Duration
	Classe          string
	LerPaneTexto    bool // quando true, exercita sanitização de `herdr pane read`
}

// Item descreve uma verificação individual do pré-voo.
type Item struct {
	Categoria         string         `json:"categoria"`
	Nome              string         `json:"nome"`
	Estado            string         `json:"estado"` // ok | aviso | erro | nao_verificado
	Codigo            string         `json:"codigo"`
	Causa             string         `json:"causa"`
	Impacto           string         `json:"impacto,omitempty"`
	Correcao          string         `json:"correcao,omitempty"`
	OperacoesAfetadas []string       `json:"operacoes_afetadas"`
	Origem            string         `json:"origem"`
	Observado         map[string]any `json:"observado,omitempty"`
}

// EstadoOperacaoResumo resume a situação de uma operação específica.
type EstadoOperacaoResumo struct {
	Estado    string   `json:"estado"` // liberada | bloqueada | nao_verificada | nao_aplicavel
	Bloqueios []string `json:"bloqueios,omitempty"`
	Lacunas   []string `json:"lacunas,omitempty"`
}

// Lacuna registra informação ausente ou não comprovada no pré-voo.
type Lacuna struct {
	Categoria string `json:"categoria"`
	Campo     string `json:"campo"`
	Codigo    string `json:"codigo"`
	Motivo    string `json:"motivo"`
}

// Resumo consolida o diagnóstico do pré-voo.
type Resumo struct {
	Erros           int    `json:"erros"`
	Avisos          int    `json:"avisos"`
	NaoVerificados  int    `json:"nao_verificados"`
	OperacaoAlvo    string `json:"operacao_alvo,omitempty"`
	EstadoAlvo      string `json:"estado_alvo,omitempty"`
	NotaAutorizacao string `json:"nota_autorizacao"`
}

// Relatorio é a saída versionada de orq despacho preflight.
type Relatorio struct {
	Versao         int                             `json:"versao"`
	GeradoEm       string                          `json:"gerado_em"`
	SomenteLeitura bool                            `json:"somente_leitura"`
	Resumo         Resumo                          `json:"resumo"`
	Operacoes      map[string]EstadoOperacaoResumo `json:"operacoes"`
	Itens          []Item                          `json:"itens"`
	Lacunas        []Lacuna                        `json:"lacunas"`
}

// CodigoSaida devolve o exit code contratual do pré-voo (C2/contrato):
//   - com --operacao: 0 se liberada, ExitConflict (4) se bloqueada ou nao_verificada.
//   - sem --operacao: 0 (diagnóstico produzido, sem autorizar operação).
func (r Relatorio) CodigoSaida() int {
	if r.Resumo.OperacaoAlvo == "" {
		return output.ExitOK
	}
	if r.Resumo.EstadoAlvo == EstadoLiberada {
		return output.ExitOK
	}
	return output.ExitConflict
}

var (
	reANSI    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	reSegredo = regexp.MustCompile(`(?i)(bearer\s+\S+|token[=:\s]+\S+|password[=:\s]+\S+|secret[=:\s]+\S+|://[^/\s:@]+:[^/\s@]+@|/s/[a-zA-Z0-9_-]{8,})`)
	reSemver  = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)
)

// SanitizarTexto remove ANSI, caracteres de controle e segredos, e limita em runas UTF-8.
func SanitizarTexto(s string, maxRunas int) string {
	s = reANSI.ReplaceAllString(s, "")
	s = reSegredo.ReplaceAllString(s, "[redigido]")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			r = ' '
		} else if r < 0x20 || r == 0x7f {
			continue
		}
		if maxRunas > 0 && n >= maxRunas-1 {
			b.WriteRune('…')
			return strings.TrimSpace(b.String())
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// SanitizarPaneRead processa a saída textual pura de `herdr pane read` sem exigir JSON
// e devolve exclusivamente metadados permitidos, sem nunca expor amostras de texto livre (B2/#436).
func SanitizarPaneRead(raw []byte) map[string]any {
	s := string(raw)
	linhas := 0
	if len(s) > 0 {
		linhas = strings.Count(s, "\n") + 1
	}
	return map[string]any{
		"formato":    "texto",
		"bytes":      len(raw),
		"linhas":     linhas,
		"utf8_valid": utf8.Valid(raw),
	}
}

func extrairSemver(s string) string { return reSemver.FindString(s) }

func compararSemver(atual, minima string) int {
	pa := parseSemver(atual)
	pm := parseSemver(minima)
	for i := 0; i < 3; i++ {
		if pa[i] < pm[i] {
			return -1
		}
		if pa[i] > pm[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(v string) [3]int {
	var p [3]int
	for i, s := range strings.Split(v, ".") {
		if i >= 3 {
			break
		}
		var n int
		_, _ = fmt.Sscanf(s, "%d", &n)
		p[i] = n
	}
	return p
}

// Executar roda todas as verificações somente leitura e retorna o relatório estruturado.
func Executar(ctx context.Context, o Opcoes) (Relatorio, error) {
	if o.OperacaoAlvo != "" && !EhOperacaoValida(o.OperacaoAlvo) {
		return Relatorio{}, &output.Error{
			Code:     "uso",
			Cause:    fmt.Sprintf("operação %q desconhecida", o.OperacaoAlvo),
			Recovery: "use " + strings.Join(OperacoesConhecidas, ", "),
			Exit:     output.ExitUsage,
		}
	}
	if o.Env == nil {
		o.Env = func(string) string { return "" }
	}
	if o.EnvProcesso == nil {
		o.EnvProcesso = o.Env
	}
	if o.Ferramentas.Env == nil {
		o.Ferramentas.Env = o.Env
	}
	if o.Ferramentas.Timeout <= 0 {
		o.Ferramentas.Timeout = 5 * time.Second
	}
	if o.VersaoCLI.API == 0 {
		o.VersaoCLI.API = api.Versao
		o.VersaoCLI.APIMin = api.VersaoMinima
	}
	if o.VersaoCLI.Versao == "" {
		o.VersaoCLI.Versao = "dev"
	}
	agora := time.Now().UTC()
	if o.Now != nil {
		agora = o.Now().UTC()
	}

	r := Relatorio{
		Versao:         VersaoPreflight,
		GeradoEm:       agora.Format(time.RFC3339),
		SomenteLeitura: true,
		Operacoes:      map[string]EstadoOperacaoResumo{},
		Itens:          []Item{},
		Lacunas:        []Lacuna{},
	}
	for _, op := range OperacoesConhecidas {
		r.Operacoes[op] = EstadoOperacaoResumo{
			Estado:    EstadoLiberada,
			Bloqueios: []string{},
			Lacunas:   []string{},
		}
	}

	addItem := func(it Item) {
		if it.OperacoesAfetadas == nil {
			it.OperacoesAfetadas = []string{}
		}
		it.Causa = SanitizarTexto(it.Causa, 220)
		it.Impacto = SanitizarTexto(it.Impacto, 220)
		it.Correcao = SanitizarTexto(it.Correcao, 220)
		r.Itens = append(r.Itens, it)
		switch it.Estado {
		case "erro":
			r.Resumo.Erros++
			for _, op := range it.OperacoesAfetadas {
				st := r.Operacoes[op]
				st.Estado = EstadoBloqueada
				st.Bloqueios = append(st.Bloqueios, it.Codigo)
				r.Operacoes[op] = st
			}
		case "nao_verificado":
			r.Resumo.NaoVerificados++
			for _, op := range it.OperacoesAfetadas {
				st := r.Operacoes[op]
				if st.Estado != EstadoBloqueada {
					st.Estado = EstadoNaoVerificada
				}
				st.Lacunas = append(st.Lacunas, it.Codigo)
				r.Operacoes[op] = st
			}
		case "aviso":
			r.Resumo.Avisos++
		}
	}
	addLacuna := func(cat, campo, codigo, motivo string) {
		r.Lacunas = append(r.Lacunas, Lacuna{
			Categoria: cat,
			Campo:     campo,
			Codigo:    codigo,
			Motivo:    SanitizarTexto(motivo, 220),
		})
	}

	// 1. Configuração e ferramentas locais.
	herdrOK := verificarFerramentas(ctx, o, addItem, addLacuna)
	dirEstado := verificarConfigEAmbiente(o, addItem)

	// 2. Servidor Central (exclusivamente via rota somente leitura /api/v1/preflight/*).
	cliCentral, infoServ := verificarCentralSomenteLeitura(ctx, o, addItem, addLacuna)
	if cliCentral != nil {
		defer cliCentral.Close()
	}

	// 2.5. Versões locais (CLI, plugin e daemon vivo) confrontadas contra a janela efetiva do servidor (S3).
	if dirEstado != "" {
		verificarBinariosEDaemon(ctx, o, dirEstado, infoServ, addItem, addLacuna)
	}

	// 3. Limites de reserva (TTL local 5s..1h, classe, titularidade e fotografia de capacidade) (B4).
	verificarReserva(ctx, o, cliCentral, infoServ, addItem, addLacuna)

	// 4. Contrato, base Git somente leitura e identidade real do Herdr (#436).
	contrato := verificarContrato(o, addItem, addLacuna)
	verificarGitSomenteLeitura(ctx, o, addItem, addLacuna)
	verificarHerdrEIdentidade(ctx, o, cliCentral, contrato, herdrOK, addItem, addLacuna)

	// Resumo final e nota de autorização.
	if o.OperacaoAlvo != "" {
		r.Resumo.OperacaoAlvo = o.OperacaoAlvo
		r.Resumo.EstadoAlvo = r.Operacoes[o.OperacaoAlvo].Estado
		r.Resumo.NotaAutorizacao = "fotografia somente leitura; a operação real deve revalidar estado, capacidade e versão antes de mutar"
	} else {
		r.Resumo.NotaAutorizacao = "diagnóstico produzido sem alvo; não autoriza operação — informe --operacao <op> para decisão"
	}
	return r, nil
}
