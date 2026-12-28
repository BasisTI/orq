// Package relatorio implementa a validação estrutural de relatórios de entrega de workers
// (rodada, SHA, PR/MR canônica, versão da entrega, completude e antiguidade) (US #189 / #145).
package relatorio

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Opcoes configura a validação de um relatório de entrega.
type Opcoes struct {
	Arquivo     string
	SHA         string
	Rodada      int
	PR          string
	PRInformada bool
	Repo        string
	InicioEpoch int64
}

// Resultado é o payload estruturado retornado pela validação do relatório.
// Mantém compatibilidade de campos e códigos de saída (0 válido, 1 inválido, 2 uso inválido)
// com o contrato original de validar-relatorio.py.
type Resultado struct {
	Valido             bool     `json:"valido"`
	Motivo             string   `json:"motivo"`
	Arquivo            string   `json:"arquivo,omitempty"`
	Detalhe            string   `json:"detalhe,omitempty"`
	Erro               string   `json:"erro,omitempty"`
	MTime              int64    `json:"mtime,omitempty"`
	InicioEpoch        int64    `json:"inicio_epoch,omitempty"`
	RodadaEsperada     int      `json:"rodada_esperada,omitempty"`
	RodadasEncontradas []int    `json:"rodadas_encontradas,omitempty"`
	PREsperada         string   `json:"pr_esperada,omitempty"`
	SHAEsperado        string   `json:"sha_esperado,omitempty"`
	SHAsEncontrados    []string `json:"shas_encontrados,omitempty"`
	VersoesEncontradas []int    `json:"versoes_encontradas,omitempty"`
	SHAEncontrado      *string  `json:"sha_encontrado,omitempty"`
	RodadaEncontrada   *int     `json:"rodada_encontrada,omitempty"`
	VersaoEncontrada   *int     `json:"versao_encontrada,omitempty"`
}

// Identidade representa uma referência canônica de PR/MR ou repositório:
// host da forja, organização (inclusive subgrupos), repositório e número.
type Identidade struct {
	Host string
	Org  string
	Repo string
	Num  string
}

func (id Identidade) vazia() bool {
	return id.Host == "" && id.Org == "" && id.Repo == "" && id.Num == ""
}

const (
	caminhoRepo = `((?:[A-Za-z0-9_.-]+/)*)([A-Za-z0-9_.-]+)`
	nomePR      = `(?:pr\s*/\s*mr|pr|mr|pull\s*request|merge\s*request)(?:\s+draft)?`
)

var (
	reSHAHex          = regexp.MustCompile(`\b([0-9a-fA-F]{7,40})\b`)
	reSHAFull         = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	reBaseOuHistorico = regexp.MustCompile(`(?i)\b(base|merge-base|origin/main|anterior|hist[oó]rico|linha de base|devolvida em)\b`)

	reRodadaHeaderPats = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?rodada(?:\*\*)?\s*[:=-]\s*r?([0-9]+)\b`),
		regexp.MustCompile(`(?i)^#\s+.*\bR([0-9]+)\b`),
	}

	reSHAField = regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?(?:sha(?:\s+head)?|commit(?:\s+head)?|head)(?:\*\*)?\s*[:=-]\s*(.+)$`)

	reCampoIncompleto = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:\*\*)?(?:status|estado|situa[çc][ãa]o|testes|evid[êe]ncias|resultado|veredito|conclus[ãa]o)(?:\*\*)?\s*[:=-]\s*(.*)$`)
	reIncompletoValor = regexp.MustCompile(`(?i)\b(aguardando testes|ainda em andamento|em andamento|incompleto|rascunho|pendente de preenchimento|pendente|todo|tbd)\b`)
	reNegacaoIncomp   = regexp.MustCompile(`(?i)\b(?:nenhum|nenhuma|sem|zero|0)\s+(?:[a-zà-ÿ0-9_-]+\s+){0,2}(?:pendentes?|pend[êe]ncias?|incompletos?|em andamento|aguardando|todo|rascunhos?)\b`)
	reLinhaIncompleta = regexp.MustCompile(`(?im)^\s*(?:\[incompleto\]|todo:|pendente de preenchimento)\b`)

	reLinkMD        = regexp.MustCompile(`^\[([^\]]*)\]\(([^)]+)\)$`)
	reHashOuBangNum = regexp.MustCompile(`[#!]\s*\d`)
	reEspacoBarra   = regexp.MustCompile(`\s*/\s*`)

	rePRURL    = regexp.MustCompile(`(?i)^https?://([^/\s]+)/` + caminhoRepo + `/(?:pull|-/merge_requests)/([0-9]+)(?:[/?#][^\s]*)?$`)
	reRepo     = regexp.MustCompile(`^` + caminhoRepo + `$`)
	rePRCurta  = regexp.MustCompile(`^` + caminhoRepo + `\s*[#!]\s*([0-9]+)$`)
	reNumeroPR = regexp.MustCompile(`^(?:pr|mr)?\s*[#!]?\s*([0-9]+)$`)

	rePRField        = regexp.MustCompile(`(?i)^\s*` + nomePR + `\s*[:=-]\s*(.*)$`)
	reEntregaField   = regexp.MustCompile(`(?i)^\s*entrega\s*[:=-]\s*(.+)$`)
	reLinkMDInline   = regexp.MustCompile(`\[([^\]]*)\]\(([^)]+)\)`)
	rePRURLInline    = regexp.MustCompile(`(?i)https?://[^/\s)>]+/` + caminhoRepo + `/(?:pull|-/merge_requests)/[0-9]+(?:[/?#][^\s)>]*)?`)
	rePRCurtaInline  = regexp.MustCompile(`\b` + caminhoRepo + `\s*[#!]\s*[0-9]+\b`)
	reVersaoFieldAny = regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?(?:vers[ãa]o|version)(?:\*\*)?\s*[:=-]\s*(.+)$`)

	reColSHA    = regexp.MustCompile(`(?i)^(?:sha|commit|head)(?:\s+(?:head|atual|da\s+entrega|da\s+rodada|de\s+entrega))?(?:\s*\([^)]*\))?$`)
	reColVer    = regexp.MustCompile(`(?i)^(?:vers[ãa]o|version)(?:\s+(?:da\s+entrega|atual|de\s+entrega))?$`)
	reColRepo   = regexp.MustCompile(`(?i)^(?:reposit[oó]rio|repo|projeto)$`)
	reColID     = regexp.MustCompile(`(?i)^(?:(?:reposit[oó]rio|repo|projeto)|` + nomePR + `|repo\s*/\s*pr)$`)
	reCelulaVer = regexp.MustCompile(`(?i)^v?([0-9]+)$`)

	reSepCelula = regexp.MustCompile(`^:?-+:?$`)
	reSepLinha  = regexp.MustCompile(`^[\s:|-]+$`)

	reSecaoEvidencia = regexp.MustCompile(`(?i)^#+\s*.*(?:evid[êe]ncias|testes|entregas|resumo|veredito|resultado|crit[ée]rios|corre[çc][õo]es)`)
	reCampoEvidencia = regexp.MustCompile(`(?i)^\s*(?:[-*]\s*)?(?:\*\*)?(?:evid[êe]ncias|testes|veredito|resultado|status)(?:\*\*)?\s*[:=-]\s*(.+)$`)
)

func contemMarcadorIncompleto(texto string) bool {
	limpo := reNegacaoIncomp.ReplaceAllString(texto, " ")
	return reIncompletoValor.MatchString(limpo)
}

func canonicalizarHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	idx := strings.LastIndex(h, ":")
	if idx >= 0 {
		portaRaw := h[idx+1:]
		if portaRaw != "" && apenasDigitos(portaRaw) {
			porta := strings.TrimLeft(portaRaw, "0")
			sufixo := ""
			if porta != "443" && porta != "80" {
				sufixo = ":" + porta
			}
			return strings.TrimSuffix(h[:idx], ".") + sufixo
		}
	}
	return strings.TrimSuffix(h, ".")
}

func apenasDigitos(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func ehPalavra(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// removerEnfaseSublinhado remove ênfase Markdown delimitada por _..._ ou __...__
// sem alterar sublinhados internos de identificadores como grupo__interno.
func removerEnfaseSublinhado(s string) string {
	if !strings.ContainsRune(s, '_') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	n := len(runes)
	i := 0
	for i < n {
		if runes[i] == '_' && (i == 0 || !ehPalavra(runes[i-1])) {
			casou := false
			// Tenta delimitador __ (se houver dois _ seguidos) e depois _.
			maxLen := 1
			if i+1 < n && runes[i+1] == '_' {
				maxLen = 2
			}
			for dlen := maxLen; dlen >= 1; dlen-- {
				ini := i + dlen
				if ini >= n || unicode.IsSpace(runes[ini]) {
					continue
				}
				// Procura o primeiro fechamento compatível após pelo menos 1 caractere (\S.*?).
				for j := ini + 1; j+dlen <= n; j++ {
					okDelim := true
					for k := 0; k < dlen; k++ {
						if runes[j+k] != '_' {
							okDelim = false
							break
						}
					}
					if !okDelim {
						continue
					}
					depois := j + dlen
					if depois == n || !ehPalavra(runes[depois]) {
						for k := ini; k < j; k++ {
							b.WriteRune(runes[k])
						}
						i = depois
						casou = true
						break
					}
				}
				if casou {
					break
				}
			}
			if casou {
				continue
			}
		}
		b.WriteRune(runes[i])
		i++
	}
	return b.String()
}

func semMarcadores(valor string) string {
	texto := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(valor, "`", ""), "*", ""))
	return removerEnfaseSublinhado(texto)
}

func prsConflitam(a, b Identidade) bool {
	if a.Host != "" && b.Host != "" && a.Host != b.Host {
		return true
	}
	if a.Org != "" && b.Org != "" && a.Org != b.Org {
		return true
	}
	if a.Repo != "" && b.Repo != "" && a.Repo != b.Repo {
		return true
	}
	if a.Num != "" && b.Num != "" && a.Num != b.Num {
		return true
	}
	return false
}

func combinar(refs []Identidade) (Identidade, bool) {
	var res Identidade
	for _, ref := range refs {
		if prsConflitam(res, ref) {
			return Identidade{}, false
		}
		if res.Host == "" {
			res.Host = ref.Host
		}
		if res.Org == "" {
			res.Org = ref.Org
		}
		if res.Repo == "" {
			res.Repo = ref.Repo
		}
		if res.Num == "" {
			res.Num = ref.Num
		}
	}
	return res, true
}

func parseReferencia(valor string, colunaRepo bool) (Identidade, bool) {
	s := strings.ToLower(semMarcadores(valor))
	if link := reLinkMD.FindStringSubmatch(s); link != nil {
		destino, okDest := parseReferencia(link[2], false)
		rotulo, okRot := parseReferencia(link[1], colunaRepo)
		if !okDest || (!okRot && reHashOuBangNum.MatchString(link[1])) {
			return Identidade{}, false
		}
		if okRot {
			return combinar([]Identidade{destino, rotulo})
		}
		return destino, true
	}

	s = strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">")
	s = reEspacoBarra.ReplaceAllString(s, "/")

	if m := rePRURL.FindStringSubmatch(s); m != nil {
		num := strings.TrimLeft(m[4], "0")
		if num == "" {
			return Identidade{}, false
		}
		return Identidade{
			Host: canonicalizarHost(m[1]),
			Org:  strings.TrimRight(m[2], "/"),
			Repo: m[3],
			Num:  num,
		}, true
	}
	if !colunaRepo {
		if m := reNumeroPR.FindStringSubmatch(s); m != nil {
			num := strings.TrimLeft(m[1], "0")
			if num == "" {
				return Identidade{}, false
			}
			return Identidade{Num: num}, true
		}
	}
	if m := rePRCurta.FindStringSubmatch(s); m != nil {
		num := strings.TrimLeft(m[3], "0")
		if num == "" {
			return Identidade{}, false
		}
		return Identidade{
			Org:  strings.TrimRight(m[1], "/"),
			Repo: m[2],
			Num:  num,
		}, true
	}
	if colunaRepo {
		if m := reRepo.FindStringSubmatch(s); m != nil {
			return Identidade{
				Org:  strings.TrimRight(m[1], "/"),
				Repo: m[2],
			}, true
		}
	}
	return Identidade{}, false
}

func extrairIdentidadeEntrega(valor string) (Identidade, bool, bool) {
	var encontradas []Identidade
	restante := valor

	for _, m := range reLinkMDInline.FindAllString(restante, -1) {
		if id, ok := parseReferencia(m, false); ok && id.Num != "" {
			encontradas = append(encontradas, id)
			restante = strings.Replace(restante, m, " ", 1)
		}
	}
	for _, u := range rePRURLInline.FindAllString(restante, -1) {
		if id, ok := parseReferencia(u, false); ok && id.Num != "" {
			encontradas = append(encontradas, id)
			restante = strings.Replace(restante, u, " ", 1)
		}
	}
	if len(encontradas) == 0 {
		for _, c := range rePRCurtaInline.FindAllString(restante, -1) {
			if id, ok := parseReferencia(c, false); ok && id.Num != "" {
				encontradas = append(encontradas, id)
			}
		}
	}
	if len(encontradas) == 0 {
		return Identidade{}, false, false
	}
	comb, ok := combinar(encontradas)
	if !ok {
		return Identidade{}, true, true
	}
	return comb, true, false
}

func shaMatch(esperado string, candidatos []string) string {
	esp := strings.ToLower(strings.TrimSpace(esperado))
	for _, c := range candidatos {
		cl := strings.ToLower(c)
		if cl == esp || strings.HasPrefix(cl, esp) || strings.HasPrefix(esp, cl) {
			return cl
		}
	}
	return ""
}

func extrairRodadasEntrega(linhas []string) []int {
	limite := len(linhas)
	if limite > 40 {
		limite = 40
	}
	var encontradas []int
	for _, ln := range linhas[:limite] {
		if reBaseOuHistorico.MatchString(ln) {
			continue
		}
		for _, pat := range reRodadaHeaderPats {
			if m := pat.FindStringSubmatch(ln); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					encontradas = append(encontradas, n)
				}
			}
		}
	}
	return encontradas
}

func splitCelulasTabela(ln string) []string {
	s := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ln), "|"), "|")
	partes := strings.Split(s, "|")
	for i := range partes {
		partes[i] = strings.TrimSpace(partes[i])
	}
	return partes
}

type parSHAVersao struct {
	sha    string
	versao *int
}

type declaracaoEntrega struct {
	pr     Identidade
	sha    string
	versao *int
}

func extrairSHAsEVersaoEntrega(linhas []string, alvo Identidade) (
	pares []parSHAVersao,
	versaoFallback *int,
	prTextualDivergente bool,
	versaoInvalida bool,
	conflito string,
) {
	var declaracoes []declaracaoEntrega
	var versoesFallback []int
	encontrouAlvo := false
	outraPRTextual := false

	registrar := func(pr *Identidade, shas []string, valores []string) {
		if pr == nil {
			if len(shas) > 0 {
				conflito = "pr_ambigua"
			}
			return
		}
		if prsConflitam(*pr, alvo) {
			return
		}
		if !pr.vazia() && len(shas) > 0 {
			encontrouAlvo = true
		}
		var versoes []int
		for _, valor := range valores {
			m := reCelulaVer.FindStringSubmatch(valor)
			if m == nil {
				versaoInvalida = true
				continue
			}
			v, err := strconv.Atoi(m[1])
			if err != nil || v < 1 {
				versaoInvalida = true
				continue
			}
			versoes = append(versoes, v)
		}
		versoesFallback = append(versoesFallback, versoes...)
		for _, sha := range shas {
			shaL := strings.ToLower(sha)
			if len(versoes) == 0 {
				declaracoes = append(declaracoes, declaracaoEntrega{pr: *pr, sha: shaL, versao: nil})
			} else {
				for _, v := range versoes {
					vc := v
					declaracoes = append(declaracoes, declaracaoEntrega{pr: *pr, sha: shaL, versao: &vc})
				}
			}
		}
	}

	correnteVal := Identidade{}
	corrente := &correnteVal
	var entregaRef *Identidade
	entregaAmbigua := false

	type campoBloco struct {
		tipo    string
		valores []string
	}
	var campos []campoBloco

	addCampo := func(tipo string, valores []string) {
		if len(campos) == 0 || campos[len(campos)-1].tipo != tipo {
			campos = append(campos, campoBloco{tipo: tipo})
		}
		campos[len(campos)-1].valores = append(campos[len(campos)-1].valores, valores...)
	}

	fecharBloco := func() {
		if len(campos) > 2 && len(campos)%2 == 1 {
			ultimo := campos[len(campos)-1]
			campos = campos[:len(campos)-1]
			campos[len(campos)-2].valores = append(campos[len(campos)-2].valores, ultimo.valores...)
		}
		for i := 0; i < len(campos); i += 2 {
			var shas, versoes []string
			fim := i + 2
			if fim > len(campos) {
				fim = len(campos)
			}
			for _, c := range campos[i:fim] {
				if c.tipo == "sha" {
					shas = c.valores
				} else if c.tipo == "versao" {
					versoes = c.valores
				}
			}
			registrar(corrente, shas, versoes)
		}
		campos = campos[:0]
	}

	var colunas []string
	for i, ln := range linhas {
		st := strings.TrimSpace(ln)
		if strings.Contains(st, "|") {
			celulasRaw := splitCelulasTabela(st)
			celulas := make([]string, len(celulasRaw))
			todasSep := true
			for idx, c := range celulasRaw {
				celulas[idx] = semMarcadores(c)
				if !reSepCelula.MatchString(celulas[idx]) {
					todasSep = false
				}
			}
			if todasSep {
				continue
			}
			separador := i+1 < len(linhas) && reSepLinha.MatchString(linhas[i+1])
			temColSHA := false
			for _, c := range celulas {
				if reColSHA.MatchString(c) {
					temColSHA = true
					break
				}
			}
			if (separador || (len(colunas) == 0 && strings.HasPrefix(st, "|"))) && temColSHA {
				fecharBloco()
				vazio := Identidade{}
				corrente = &vazio
				colunas = celulas
				continue
			}
			if len(colunas) > 0 {
				var shas, versoes []string
				var refs []Identidade
				invalida := false
				limite := len(colunas)
				if len(celulas) < limite {
					limite = len(celulas)
				}
				for idx := 0; idx < limite; idx++ {
					nome := colunas[idx]
					valor := celulas[idx]
					if reColSHA.MatchString(nome) {
						shas = append(shas, reSHAHex.FindAllString(valor, -1)...)
					} else if reColVer.MatchString(nome) {
						vl := strings.ToLower(valor)
						if vl != "" && vl != "-" && vl != "—" && vl != "n/a" {
							versoes = append(versoes, valor)
						}
					} else if reColID.MatchString(nome) {
						ref, ok := parseReferencia(valor, reColRepo.MatchString(nome))
						if ok {
							refs = append(refs, ref)
						} else if valor != "" {
							invalida = true
						}
					}
				}
				temColID := false
				for _, c := range colunas {
					if reColID.MatchString(c) {
						temColID = true
						break
					}
				}
				if len(refs) == 0 && temColID {
					invalida = true
				}
				if invalida {
					registrar(nil, shas, versoes)
				} else if comb, ok := combinar(refs); ok {
					registrar(&comb, shas, versoes)
				} else {
					registrar(nil, shas, versoes)
				}
				continue
			}
		}
		colunas = nil

		semPref := strings.TrimPrefix(strings.TrimPrefix(st, "-"), "+")
		texto := semMarcadores(semPref)
		if mPR := rePRField.FindStringSubmatch(texto); mPR != nil {
			fecharBloco()
			if ref, ok := parseReferencia(mPR[1], false); ok {
				refCopy := ref
				corrente = &refCopy
				if prsConflitam(ref, alvo) {
					outraPRTextual = true
				}
			} else {
				corrente = nil
			}
		} else if mEnt := reEntregaField.FindStringSubmatch(texto); mEnt != nil {
			id, achou, amb := extrairIdentidadeEntrega(mEnt[1])
			if amb {
				entregaAmbigua = true
				if corrente != nil && corrente.vazia() {
					corrente = nil
				}
			} else if achou {
				if entregaRef != nil {
					if comb, ok := combinar([]Identidade{*entregaRef, id}); ok {
						combCopy := comb
						entregaRef = &combCopy
					} else {
						entregaAmbigua = true
					}
				} else {
					idCopy := id
					entregaRef = &idCopy
				}
				if prsConflitam(id, alvo) {
					outraPRTextual = true
				}
				if corrente != nil && corrente.vazia() {
					idCopy := id
					corrente = &idCopy
				}
			}
		} else if reBaseOuHistorico.MatchString(ln) {
			continue
		} else if mVer := reVersaoFieldAny.FindStringSubmatch(texto); mVer != nil {
			addCampo("versao", []string{strings.TrimSpace(mVer[1])})
		} else if mSHA := reSHAField.FindStringSubmatch(texto); mSHA != nil {
			addCampo("sha", reSHAHex.FindAllString(mSHA[1], -1))
		}
	}
	fecharBloco()

	// Promove declarações textuais sem PR explícita para a identidade do campo estruturado Entrega:.
	if entregaAmbigua {
		for _, d := range declaracoes {
			if d.pr.vazia() {
				conflito = "pr_ambigua"
				break
			}
		}
	} else if entregaRef != nil {
		filtradas := make([]declaracaoEntrega, 0, len(declaracoes))
		for _, d := range declaracoes {
			if d.pr.vazia() {
				d.pr = *entregaRef
				if prsConflitam(d.pr, alvo) {
					outraPRTextual = true
					continue
				}
				encontrouAlvo = true
			}
			filtradas = append(filtradas, d)
		}
		declaracoes = filtradas
	}

	// O SHA esperado não pode desambiguar um alvo curto que corresponde a duas organizações ou forjas diferentes.
	if alvo.Num != "" {
		todasIDs := make([]Identidade, 0, len(declaracoes))
		for _, d := range declaracoes {
			todasIDs = append(todasIDs, d.pr)
		}
		if _, ok := combinar(todasIDs); !ok {
			conflito = "pr_ambigua"
		}
	}

	type idSHA struct {
		id  Identidade
		sha string
	}
	// Chave de versão: 0 representa nil (sem versão), >= 1 representa versão explícita.
	porVersao := make(map[int][]idSHA)
	for _, d := range declaracoes {
		vk := 0
		if d.versao != nil {
			vk = *d.versao
		}
		grupo := porVersao[vk]
		for _, prev := range grupo {
			if !prsConflitam(d.pr, prev.id) && shaMatch(d.sha, []string{prev.sha}) == "" {
				if conflito == "" {
					conflito = "sha_ambiguo"
				}
				break
			}
		}
		porVersao[vk] = append(grupo, idSHA{id: d.pr, sha: d.sha})
	}

	// Sem versão, o SHA precisa concordar com alguma entrega versionada da mesma PR.
	for _, semV := range porVersao[0] {
		var versionados []string
		for _, d := range declaracoes {
			if d.versao != nil && !prsConflitam(semV.id, d.pr) {
				versionados = append(versionados, d.sha)
			}
		}
		if len(versionados) > 0 && shaMatch(semV.sha, versionados) == "" {
			if conflito == "" {
				conflito = "sha_ambiguo"
			}
		}
	}

	pares = make([]parSHAVersao, 0, len(declaracoes))
	for _, d := range declaracoes {
		pares = append(pares, parSHAVersao{sha: d.sha, versao: d.versao})
	}
	if len(versoesFallback) > 0 {
		v := versoesFallback[0]
		versaoFallback = &v
	}
	return pares, versaoFallback, outraPRTextual && !encontrouAlvo, versaoInvalida, conflito
}

func temEvidenciaPreenchida(linhas []string) bool {
	for _, ln := range linhas {
		if m := reCampoEvidencia.FindStringSubmatch(ln); m != nil {
			val := strings.Trim(m[1], " `*-_")
			if val != "" && !contemMarcadorIncompleto(val) {
				return true
			}
		}
	}
	nivelSecao := 0
	for _, ln := range linhas {
		st := strings.TrimSpace(ln)
		if strings.HasPrefix(st, "#") {
			nivel := len(st) - len(strings.TrimLeft(st, "#"))
			if reSecaoEvidencia.MatchString(st) {
				nivelSecao = nivel
			} else if nivelSecao > 0 && nivel <= nivelSecao {
				nivelSecao = 0
			}
			continue
		}
		if nivelSecao > 0 && st != "" && !strings.HasPrefix(st, "<!--") && !contemMarcadorIncompleto(st) {
			return true
		}
	}
	return false
}

func splitLinhas(texto string) []string {
	// Equivalente a str.splitlines() em Python (remove \r\n e \n).
	texto = strings.ReplaceAll(texto, "\r\n", "\n")
	texto = strings.ReplaceAll(texto, "\r", "\n")
	texto = strings.TrimSuffix(texto, "\n")
	if texto == "" {
		return nil
	}
	return strings.Split(texto, "\n")
}

// Validar executa a validação estrutural completa do relatório e devolve o resultado
// estruturado e o código de saída canônico (0 válido, 1 inválido, 2 uso inválido).
func Validar(opts Opcoes) (Resultado, int) {
	if strings.TrimSpace(opts.Arquivo) == "" {
		return Resultado{Valido: false, Motivo: "uso_invalido"}, 2
	}

	var alvo Identidade
	if opts.PRInformada || opts.PR != "" {
		ref, ok := parseReferencia(opts.PR, false)
		if !ok || ref.Repo == "" || ref.Num == "" {
			return Resultado{Valido: false, Motivo: "pr_esperada_invalida"}, 2
		}
		alvo = ref
	}
	if opts.Repo != "" {
		repo, ok := parseReferencia(opts.Repo, true)
		if !ok || repo.Num != "" || prsConflitam(alvo, repo) {
			return Resultado{Valido: false, Motivo: "repo_esperado_invalido"}, 2
		}
		comb, ok := combinar([]Identidade{alvo, repo})
		if !ok {
			return Resultado{Valido: false, Motivo: "repo_esperado_invalido"}, 2
		}
		alvo = comb
	}

	shaEsperado := ""
	if opts.SHA != "" {
		s := strings.ToLower(strings.TrimSpace(opts.SHA))
		if !reSHAFull.MatchString(s) {
			return Resultado{Valido: false, Motivo: "sha_esperado_invalido"}, 2
		}
		shaEsperado = s
	}

	if opts.Rodada < 0 {
		return Resultado{Valido: false, Motivo: "rodada_esperada_invalida"}, 2
	}

	info, err := os.Stat(opts.Arquivo)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Resultado{Valido: false, Motivo: "ausente", Arquivo: opts.Arquivo}, 1
		}
		return Resultado{Valido: false, Motivo: "ilegivel", Arquivo: opts.Arquivo, Erro: err.Error()}, 1
	}
	if !info.Mode().IsRegular() {
		return Resultado{Valido: false, Motivo: "nao_e_arquivo", Arquivo: opts.Arquivo}, 1
	}
	if info.Size() == 0 {
		return Resultado{Valido: false, Motivo: "vazio", Arquivo: opts.Arquivo}, 1
	}

	if opts.InicioEpoch > 0 && info.ModTime().Unix() < opts.InicioEpoch {
		return Resultado{
			Valido:      false,
			Motivo:      "antigo",
			Arquivo:     opts.Arquivo,
			MTime:       info.ModTime().Unix(),
			InicioEpoch: opts.InicioEpoch,
		}, 1
	}

	raw, err := os.ReadFile(opts.Arquivo)
	if err != nil {
		return Resultado{Valido: false, Motivo: "ilegivel", Erro: err.Error()}, 1
	}
	if !utf8.Valid(raw) {
		return Resultado{Valido: false, Motivo: "ilegivel", Erro: "UTF-8 inválido"}, 1
	}
	texto := string(raw)

	linhasRaw := splitLinhas(texto)
	naoVazias := 0
	for _, ln := range linhasRaw {
		if strings.TrimSpace(ln) != "" {
			naoVazias++
		}
	}
	if naoVazias < 3 {
		return Resultado{Valido: false, Motivo: "incompleto", Detalhe: "conteúdo insuficiente"}, 1
	}

	if reLinhaIncompleta.MatchString(texto) {
		return Resultado{Valido: false, Motivo: "incompleto", Detalhe: "marcador de incompleto encontrado"}, 1
	}

	for _, m := range reCampoIncompleto.FindAllStringSubmatch(texto, -1) {
		val := strings.TrimSpace(m[1])
		if val == "" || contemMarcadorIncompleto(val) {
			det := val
			if det == "" {
				det = "vazio"
			}
			return Resultado{
				Valido:  false,
				Motivo:  "incompleto",
				Detalhe: fmt.Sprintf("campo de entrega incompleto: %s", det),
			}, 1
		}
	}

	if !temEvidenciaPreenchida(linhasRaw) {
		return Resultado{
			Valido:  false,
			Motivo:  "incompleto",
			Detalhe: "seção ou campo de evidências/testes ausente ou vazio",
		}, 1
	}

	rodadasEncontradas := extrairRodadasEntrega(linhasRaw)
	if opts.Rodada > 0 {
		if len(rodadasEncontradas) == 0 {
			return Resultado{
				Valido:         false,
				Motivo:         "rodada_ausente",
				RodadaEsperada: opts.Rodada,
			}, 1
		}
		achou := false
		for _, r := range rodadasEncontradas {
			if r == opts.Rodada {
				achou = true
				break
			}
		}
		if !achou {
			return Resultado{
				Valido:             false,
				Motivo:             "rodada_divergente",
				RodadaEsperada:     opts.Rodada,
				RodadasEncontradas: unicosIntOrdenados(rodadasEncontradas),
			}, 1
		}
	}

	paresEncontrados, versaoFallback, prTextualDivergente, versaoInvalida, conflitoIdentidade := extrairSHAsEVersaoEntrega(linhasRaw, alvo)
	shasEncontrados := make([]string, 0, len(paresEncontrados))
	for _, p := range paresEncontrados {
		shasEncontrados = append(shasEncontrados, p.sha)
	}

	prOuRepo := opts.PR
	if prOuRepo == "" {
		prOuRepo = opts.Repo
	}

	if conflitoIdentidade != "" {
		return Resultado{
			Valido:      false,
			Motivo:      conflitoIdentidade,
			PREsperada:  prOuRepo,
			SHAEsperado: shaEsperado,
		}, 1
	}
	if prTextualDivergente {
		return Resultado{
			Valido:     false,
			Motivo:     "pr_divergente",
			PREsperada: prOuRepo,
		}, 1
	}
	if versaoInvalida {
		return Resultado{
			Valido:  false,
			Motivo:  "versao_invalida",
			Detalhe: "versão explícita inválida (deve ser inteiro >= 1)",
		}, 1
	}
	if (opts.PR != "" || shaEsperado != "") && len(shasEncontrados) == 0 {
		return Resultado{
			Valido:      false,
			Motivo:      "sha_ausente",
			SHAEsperado: shaEsperado,
		}, 1
	}

	var shaOK *string
	versaoEncontrada := versaoFallback

	if shaEsperado != "" {
		var casados []parSHAVersao
		for _, p := range paresEncontrados {
			cl := strings.ToLower(p.sha)
			if cl == shaEsperado || strings.HasPrefix(cl, shaEsperado) || strings.HasPrefix(shaEsperado, cl) {
				casados = append(casados, parSHAVersao{sha: cl, versao: p.versao})
			}
		}
		if len(casados) == 0 {
			unicos := unicosStringOrdenados(shasEncontrados)
			if len(unicos) > 5 {
				unicos = unicos[:5]
			}
			return Resultado{
				Valido:          false,
				Motivo:          "sha_divergente",
				SHAEsperado:     shaEsperado,
				SHAsEncontrados: unicos,
			}, 1
		}
		versoesDistintas, temSemVersao := coletarVersoesDistintas(casados)
		if len(versoesDistintas) > 1 || (len(versoesDistintas) == 1 && temSemVersao) {
			return Resultado{
				Valido:             false,
				Motivo:             "versao_ambigua",
				SHAEsperado:        shaEsperado,
				VersoesEncontradas: versoesDistintas,
			}, 1
		}
		s := casados[0].sha
		shaOK = &s
		if len(versoesDistintas) == 1 {
			v := versoesDistintas[0]
			versaoEncontrada = &v
		} else {
			versaoEncontrada = nil
		}
	} else if len(paresEncontrados) > 0 {
		versoesDistintas, _ := coletarVersoesDistintas(paresEncontrados)
		if len(versoesDistintas) > 1 {
			return Resultado{
				Valido:             false,
				Motivo:             "versao_ambigua",
				VersoesEncontradas: versoesDistintas,
			}, 1
		}
		if len(versoesDistintas) == 1 {
			v := versoesDistintas[0]
			versaoEncontrada = &v
		} else {
			versaoEncontrada = versaoFallback
		}
	}

	if shaOK == nil && len(shasEncontrados) > 0 {
		s := shasEncontrados[0]
		shaOK = &s
	}

	var rodadaOK *int
	if opts.Rodada > 0 {
		r := opts.Rodada
		rodadaOK = &r
	} else if len(rodadasEncontradas) > 0 {
		r := rodadasEncontradas[0]
		rodadaOK = &r
	}

	return Resultado{
		Valido:           true,
		Motivo:           "ok",
		Arquivo:          opts.Arquivo,
		SHAEncontrado:    shaOK,
		RodadaEncontrada: rodadaOK,
		VersaoEncontrada: versaoEncontrada,
	}, 0
}

func unicosIntOrdenados(in []int) []int {
	visto := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, n := range in {
		if !visto[n] {
			visto[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

func unicosStringOrdenados(in []string) []string {
	visto := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !visto[s] {
			visto[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func coletarVersoesDistintas(pares []parSHAVersao) ([]int, bool) {
	visto := make(map[int]bool)
	var out []int
	temSemVersao := false
	for _, p := range pares {
		if p.versao == nil {
			temSemVersao = true
			continue
		}
		if !visto[*p.versao] {
			visto[*p.versao] = true
			out = append(out, *p.versao)
		}
	}
	sort.Ints(out)
	return out, temSemVersao
}
